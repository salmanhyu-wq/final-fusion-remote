#include "media.h"

#include <math.h>
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#include <SDL2/SDL.h>
#include <SDL2/SDL_syswm.h>
#include <X11/Xlib.h>

#include <libavcodec/avcodec.h>
#include <libavutil/hwcontext.h>
#include <libavutil/imgutils.h>
#include <libavutil/mem.h>
#include <libswscale/swscale.h>

#include <opus/opus.h>
#include <png.h>
#include <pango/pangocairo.h>

#define AUDIO_SAMPLE_RATE 48000
#define AUDIO_CHANNELS 2
#define AUDIO_MAX_FRAME_SAMPLES 2880
#define AUDIO_DROP_BYTES (AUDIO_SAMPLE_RATE * AUDIO_CHANNELS * sizeof(float) / 10) /* ~100ms */

struct FFMedia {
    SDL_Window *window;
    SDL_Renderer *renderer;
    SDL_Texture *video_tex;
    Uint32 tex_fmt;
    int tex_w, tex_h;

    int fullscreen;
    int grab_shortcuts;
    int x11_grabbed;
    int window_focused;
    int local_cursor_visible;
    double screen_margin;
    int redraw_needed;

    SDL_Rect video_rect;
    int win_w, win_h;
    int out_w, out_h;

    /* FFmpeg H.264 decoder (protected by video_mu) */
    pthread_mutex_t video_mu;
    AVCodecContext *dec;
    AVBufferRef *hw_device_ctx;
    int hw_accel_active;
    struct SwsContext *sws;
    int sws_w, sws_h, sws_fmt;
    AVPacket *pkt;
    AVFrame *frame;
    AVFrame *sw_frame;

    uint8_t *sps;
    int sps_len;
    uint8_t *pps;
    int pps_len;
    int nal_len_size;
    int waiting_keyframe;
    int decode_errors;

    /* Staging video frame for main-thread GPU upload (direct NV12 or YUV420P) */
    uint8_t *yuv_y;
    uint8_t *yuv_u;
    uint8_t *yuv_v;
    int yuv_w, yuv_h;
    int yuv_is_nv12;
    int yuv_dirty;

    /* Opus audio (protected by audio_mu) */
    pthread_mutex_t audio_mu;
    OpusDecoder *opus;
    SDL_AudioDeviceID audio_dev;
    uint32_t next_audio_seq;
    int audio_seq_valid;

    /* Cursor, toast, flash, delayed indicator (protected by ui_mu) */
    pthread_mutex_t ui_mu;
    SDL_Cursor *remote_cursor;
    SDL_Cursor *crosshair_cursor;
    SDL_Cursor *arrow_cursor;
    uint8_t *pending_cursor_png;
    int pending_cursor_len;
    int pending_cursor_scale;
    int pending_cursor_hx;
    int pending_cursor_hy;
    int cursor_dirty;

    char pending_toast[512];
    int pending_toast_ms;
    int toast_dirty;
    SDL_Texture *toast_tex;
    int toast_w, toast_h;
    uint64_t toast_until_ms;

    int flash_requested;
    uint64_t flash_until_ms;
    int delayed;

    /* Screenshot area drag state (main thread only) */
    int selecting_screenshot;
    int drag_active;
    double drag_x1, drag_y1;
    double drag_x2, drag_y2;
};

static uint64_t now_ms(void) {
    return (uint64_t)SDL_GetTicks64();
}

static enum AVPixelFormat choose_vaapi_format(AVCodecContext *ctx, const enum AVPixelFormat *pix_fmts) {
    (void)ctx;
    for (const enum AVPixelFormat *p = pix_fmts; *p != AV_PIX_FMT_NONE; p++) {
        if (*p == AV_PIX_FMT_VAAPI) {
            return *p;
        }
    }
    return pix_fmts[0];
}

static void update_x11_grab(FFMedia *m, int want_grab) {
    if (!m || !m->window) return;
    SDL_SysWMinfo wm;
    SDL_VERSION(&wm.version);
    if (!SDL_GetWindowWMInfo(m->window, &wm) || wm.subsystem != SDL_SYSWM_X11) {
        m->x11_grabbed = 0;
        return;
    }
    Display *dpy = wm.info.x11.display;
    Window win = wm.info.x11.window;
    if (!dpy || !win) return;

    if (want_grab && m->fullscreen && m->grab_shortcuts && m->window_focused) {
        if (!m->x11_grabbed) {
            int res = XGrabKeyboard(dpy, win, False, GrabModeAsync, GrabModeAsync, CurrentTime);
            XFlush(dpy);
            m->x11_grabbed = (res == GrabSuccess) ? 1 : 0;
        }
    } else if (m->x11_grabbed) {
        XUngrabKeyboard(dpy, CurrentTime);
        XFlush(dpy);
        m->x11_grabbed = 0;
    }
}

static void compute_video_rect(FFMedia *m) {
    SDL_GetWindowSize(m->window, &m->win_w, &m->win_h);
    SDL_GetRendererOutputSize(m->renderer, &m->out_w, &m->out_h);
    if (m->out_w <= 0) m->out_w = m->win_w;
    if (m->out_h <= 0) m->out_h = m->win_h;

    int vw = m->tex_w > 0 ? m->tex_w : m->out_w;
    int vh = m->tex_h > 0 ? m->tex_h : m->out_h;
    if (vw <= 0 || vh <= 0 || m->out_w <= 0 || m->out_h <= 0) {
        m->video_rect = (SDL_Rect){0, 0, m->out_w, m->out_h};
        return;
    }
    int avail_w = m->out_w;
    int avail_h = m->out_h;
    if (m->screen_margin > 0.0 && m->screen_margin < 0.25) {
        avail_w = (int)llround((double)m->out_w * (1.0 - 2.0 * m->screen_margin));
        avail_h = (int)llround((double)m->out_h * (1.0 - 2.0 * m->screen_margin));
    }
    double sx = (double)avail_w / (double)vw;
    double sy = (double)avail_h / (double)vh;
    double s = sx < sy ? sx : sy;
    int dw = (int)llround((double)vw * s);
    int dh = (int)llround((double)vh * s);
    if (dw > avail_w) dw = avail_w;
    if (dh > avail_h) dh = avail_h;
    m->video_rect.x = (m->out_w - dw) / 2;
    m->video_rect.y = (m->out_h - dh) / 2;
    m->video_rect.w = dw;
    m->video_rect.h = dh;
}

static int map_window_point(FFMedia *m, int wx, int wy, double *nx, double *ny) {
    if (m->win_w <= 0 || m->win_h <= 0 || m->video_rect.w <= 0 || m->video_rect.h <= 0) {
        *nx = 0;
        *ny = 0;
        return 0;
    }
    double scale_x = (double)m->out_w / (double)m->win_w;
    double scale_y = (double)m->out_h / (double)m->win_h;
    double px = (double)wx * scale_x;
    double py = (double)wy * scale_y;
    double rx = (px - (double)m->video_rect.x) / (double)m->video_rect.w;
    double ry = (py - (double)m->video_rect.y) / (double)m->video_rect.h;
    int inside = (rx >= 0.0 && rx <= 1.0 && ry >= 0.0 && ry <= 1.0);
    if (rx < 0.0) rx = 0.0;
    if (rx > 1.0) rx = 1.0;
    if (ry < 0.0) ry = 0.0;
    if (ry > 1.0) ry = 1.0;
    *nx = rx;
    *ny = ry;
    return inside;
}

int ff_media_query_screen(int *logical_w, int *logical_h, int *physical_w, int *physical_h) {
    *logical_w = 1440;
    *logical_h = 900;
    *physical_w = 1440;
    *physical_h = 900;

    if (SDL_Init(SDL_INIT_VIDEO) != 0) {
        return -1;
    }
    SDL_DisplayMode dm;
    if (SDL_GetDesktopDisplayMode(0, &dm) == 0 && dm.w >= 640 && dm.h >= 480) {
        *physical_w = dm.w;
        *physical_h = dm.h;
        *logical_w = dm.w;
        *logical_h = dm.h;
        /* On HiDPI displays (e.g. 2560x1600 Retina 13"), macOS logical size is half physical. */
        if (dm.w >= 2560 && dm.h >= 1440 && (dm.w % 2 == 0) && (dm.h % 2 == 0)) {
            *logical_w = dm.w / 2;
            *logical_h = dm.h / 2;
        }
    }
    SDL_Quit();
    return 0;
}

static void init_decoder_locked(FFMedia *m, int use_hw) {
    if (m->dec) {
        avcodec_free_context(&m->dec);
    }
    if (m->hw_device_ctx) {
        av_buffer_unref(&m->hw_device_ctx);
    }
    m->hw_accel_active = 0;

    const AVCodec *codec = avcodec_find_decoder(AV_CODEC_ID_H264);
    if (!codec) return;

    m->dec = avcodec_alloc_context3(codec);
    if (!m->dec) return;

    m->dec->flags |= AV_CODEC_FLAG_LOW_DELAY;
    m->dec->flags2 |= AV_CODEC_FLAG2_FAST;

    if (use_hw && access("/dev/dri/renderD128", R_OK | W_OK) == 0) {
        AVBufferRef *hw = NULL;
        int ret = av_hwdevice_ctx_create(&hw, AV_HWDEVICE_TYPE_VAAPI, "/dev/dri/renderD128", NULL, 0);
        if (ret < 0 && getenv("LIBVA_DRIVER_NAME") == NULL &&
            access("/usr/lib/x86_64-linux-gnu/dri/i965_drv_video.so", R_OK) == 0) {
            setenv("LIBVA_DRIVER_NAME", "i965", 1);
            ret = av_hwdevice_ctx_create(&hw, AV_HWDEVICE_TYPE_VAAPI, "/dev/dri/renderD128", NULL, 0);
        }
        if (ret >= 0 && hw != NULL) {
            m->hw_device_ctx = hw;
            m->dec->hw_device_ctx = av_buffer_ref(hw);
            m->dec->get_format = choose_vaapi_format;
            m->hw_accel_active = 1;
        }
    }

    if (!m->hw_accel_active) {
        m->dec->thread_count = 4;
        m->dec->thread_type = FF_THREAD_SLICE;
    }

    if (avcodec_open2(m->dec, codec, NULL) < 0) {
        avcodec_free_context(&m->dec);
        if (m->hw_device_ctx) {
            av_buffer_unref(&m->hw_device_ctx);
        }
        m->hw_accel_active = 0;
        if (use_hw) {
            init_decoder_locked(m, 0);
        }
    }
}

FFMedia *ff_media_create(const char *title, int fullscreen, int grab_shortcuts, int enable_audio, double screen_margin) {
    SDL_SetHint(SDL_HINT_VIDEO_X11_NET_WM_BYPASS_COMPOSITOR, "0");
    SDL_SetHint(SDL_HINT_RENDER_SCALE_QUALITY, "linear");
    SDL_SetHint(SDL_HINT_GRAB_KEYBOARD, "1");

    Uint32 init_flags = SDL_INIT_VIDEO | SDL_INIT_EVENTS;
    if (enable_audio) init_flags |= SDL_INIT_AUDIO;
    if (SDL_Init(init_flags) != 0) {
        return NULL;
    }

    FFMedia *m = (FFMedia *)calloc(1, sizeof(FFMedia));
    if (!m) {
        SDL_Quit();
        return NULL;
    }
    pthread_mutex_init(&m->video_mu, NULL);
    pthread_mutex_init(&m->audio_mu, NULL);
    pthread_mutex_init(&m->ui_mu, NULL);

    m->fullscreen = fullscreen ? 1 : 0;
    m->grab_shortcuts = grab_shortcuts ? 1 : 0;
    m->window_focused = 1;
    m->local_cursor_visible = 1;
    m->screen_margin = screen_margin;
    m->redraw_needed = 1;
    m->waiting_keyframe = 1;

    Uint32 win_flags = SDL_WINDOW_SHOWN | SDL_WINDOW_RESIZABLE | SDL_WINDOW_ALLOW_HIGHDPI;
    if (m->fullscreen) win_flags |= SDL_WINDOW_FULLSCREEN_DESKTOP;

    m->window = SDL_CreateWindow(title ? title : "Final Fusion",
                                 SDL_WINDOWPOS_CENTERED, SDL_WINDOWPOS_CENTERED,
                                 1280, 800, win_flags);
    if (!m->window) {
        ff_media_destroy(m);
        return NULL;
    }

    /* Omit PRESENTVSYNC blocking so decoded frames display immediately with zero cadence judder! */
    m->renderer = SDL_CreateRenderer(m->window, -1, SDL_RENDERER_ACCELERATED);
    if (!m->renderer) {
        m->renderer = SDL_CreateRenderer(m->window, -1, SDL_RENDERER_SOFTWARE);
    }
    if (!m->renderer) {
        ff_media_destroy(m);
        return NULL;
    }
    SDL_SetRenderDrawBlendMode(m->renderer, SDL_BLENDMODE_BLEND);

    m->pkt = av_packet_alloc();
    m->frame = av_frame_alloc();
    m->sw_frame = av_frame_alloc();
    init_decoder_locked(m, 1);

    m->crosshair_cursor = SDL_CreateSystemCursor(SDL_SYSTEM_CURSOR_CROSSHAIR);
    m->arrow_cursor = SDL_CreateSystemCursor(SDL_SYSTEM_CURSOR_ARROW);

    if (enable_audio) {
        int opus_err = 0;
        m->opus = opus_decoder_create(AUDIO_SAMPLE_RATE, AUDIO_CHANNELS, &opus_err);
        if (m->opus && opus_err == OPUS_OK) {
            SDL_AudioSpec want, have;
            SDL_zero(want);
            want.freq = AUDIO_SAMPLE_RATE;
            want.format = AUDIO_F32SYS;
            want.channels = AUDIO_CHANNELS;
            want.samples = 480; /* 10ms interactive buffer */
            m->audio_dev = SDL_OpenAudioDevice(NULL, 0, &want, &have, 0);
            if (m->audio_dev != 0) {
                SDL_PauseAudioDevice(m->audio_dev, 0);
            }
        }
    }

    compute_video_rect(m);
    update_x11_grab(m, 1);
    return m;
}

void ff_media_destroy(FFMedia *m) {
    if (!m) return;
    update_x11_grab(m, 0);

    pthread_mutex_lock(&m->audio_mu);
    if (m->audio_dev != 0) {
        SDL_ClearQueuedAudio(m->audio_dev);
        SDL_CloseAudioDevice(m->audio_dev);
        m->audio_dev = 0;
    }
    if (m->opus) {
        opus_decoder_destroy(m->opus);
        m->opus = NULL;
    }
    pthread_mutex_unlock(&m->audio_mu);

    pthread_mutex_lock(&m->video_mu);
    if (m->sws) sws_freeContext(m->sws);
    if (m->dec) avcodec_free_context(&m->dec);
    if (m->hw_device_ctx) av_buffer_unref(&m->hw_device_ctx);
    if (m->pkt) av_packet_free(&m->pkt);
    if (m->frame) av_frame_free(&m->frame);
    if (m->sw_frame) av_frame_free(&m->sw_frame);
    free(m->sps);
    free(m->pps);
    free(m->yuv_y);
    free(m->yuv_u);
    free(m->yuv_v);
    pthread_mutex_unlock(&m->video_mu);

    pthread_mutex_lock(&m->ui_mu);
    free(m->pending_cursor_png);
    pthread_mutex_unlock(&m->ui_mu);

    if (m->remote_cursor) SDL_FreeCursor(m->remote_cursor);
    if (m->crosshair_cursor) SDL_FreeCursor(m->crosshair_cursor);
    if (m->arrow_cursor) SDL_FreeCursor(m->arrow_cursor);
    if (m->toast_tex) SDL_DestroyTexture(m->toast_tex);
    if (m->video_tex) SDL_DestroyTexture(m->video_tex);
    if (m->renderer) SDL_DestroyRenderer(m->renderer);
    if (m->window) SDL_DestroyWindow(m->window);

    pthread_mutex_destroy(&m->video_mu);
    pthread_mutex_destroy(&m->audio_mu);
    pthread_mutex_destroy(&m->ui_mu);
    free(m);
    SDL_Quit();
}

static uint32_t read_be32(const uint8_t *p) {
    return ((uint32_t)p[0] << 24) | ((uint32_t)p[1] << 16) | ((uint32_t)p[2] << 8) | (uint32_t)p[3];
}

int ff_media_set_format(FFMedia *m, const uint8_t *data, int len) {
    if (!m || !data || len < 14) return -1;
    uint32_t sps_len = read_be32(data);
    if (sps_len < 1 || sps_len > 4000 || (int)(4 + sps_len + 8) >= len) return -1;
    uint32_t pps_len = read_be32(data + 4 + sps_len);
    if (pps_len < 1 || pps_len > 4000 || (int)(12 + sps_len + pps_len) != len) return -1;
    uint32_t nal_size = read_be32(data + 8 + sps_len + pps_len);
    if (nal_size != 1 && nal_size != 2 && nal_size != 4) return -1;

    pthread_mutex_lock(&m->video_mu);
    free(m->sps);
    free(m->pps);
    m->sps = (uint8_t *)malloc(sps_len);
    m->pps = (uint8_t *)malloc(pps_len);
    if (!m->sps || !m->pps) {
        free(m->sps);
        free(m->pps);
        m->sps = NULL;
        m->pps = NULL;
        pthread_mutex_unlock(&m->video_mu);
        return -1;
    }
    memcpy(m->sps, data + 4, sps_len);
    memcpy(m->pps, data + 8 + sps_len, pps_len);
    m->sps_len = (int)sps_len;
    m->pps_len = (int)pps_len;
    m->nal_len_size = (int)nal_size;
    m->waiting_keyframe = 1;
    m->decode_errors = 0;
    if (m->dec) avcodec_flush_buffers(m->dec);
    pthread_mutex_unlock(&m->video_mu);
    return 0;
}

static int append_annexb(uint8_t **buf, size_t *len, size_t *cap, const uint8_t *nal, size_t nlen) {
    size_t need = *len + 4 + nlen;
    if (need > *cap) {
        size_t ncap = need + 4096;
        uint8_t *nb = (uint8_t *)realloc(*buf, ncap);
        if (!nb) return -1;
        *buf = nb;
        *cap = ncap;
    }
    uint8_t *dst = *buf + *len;
    dst[0] = 0; dst[1] = 0; dst[2] = 0; dst[3] = 1;
    memcpy(dst + 4, nal, nlen);
    *len = need;
    return 0;
}

static int store_yuv_frame_locked(FFMedia *m, AVFrame *src) {
    int w = src->width;
    int h = src->height;
    if (w < 2 || h < 2 || w > 4096 || h > 4096) return -1;

    int is_nv12 = (src->format == AV_PIX_FMT_NV12);
    if (m->yuv_w != w || m->yuv_h != h || m->yuv_is_nv12 != is_nv12) {
        free(m->yuv_y);
        free(m->yuv_u);
        free(m->yuv_v);
        m->yuv_y = (uint8_t *)malloc((size_t)w * (size_t)h);
        if (is_nv12) {
            m->yuv_u = (uint8_t *)malloc((size_t)w * (size_t)((h + 1) / 2));
            m->yuv_v = NULL;
        } else {
            m->yuv_u = (uint8_t *)malloc((size_t)((w + 1) / 2) * (size_t)((h + 1) / 2));
            m->yuv_v = (uint8_t *)malloc((size_t)((w + 1) / 2) * (size_t)((h + 1) / 2));
        }
        if (!m->yuv_y || !m->yuv_u || (!is_nv12 && !m->yuv_v)) {
            m->yuv_w = 0;
            m->yuv_h = 0;
            return -1;
        }
        m->yuv_w = w;
        m->yuv_h = h;
        m->yuv_is_nv12 = is_nv12;
    }

    /* Fast path 1: Direct NV12 copy from Intel VA-API (ZERO sws_scale CPU cost!) */
    if (is_nv12) {
        if (src->linesize[0] == w) {
            memcpy(m->yuv_y, src->data[0], (size_t)w * (size_t)h);
        } else {
            for (int y = 0; y < h; y++) {
                memcpy(m->yuv_y + y * w, src->data[0] + y * src->linesize[0], (size_t)w);
            }
        }
        int ch = (h + 1) / 2;
        if (src->linesize[1] == w) {
            memcpy(m->yuv_u, src->data[1], (size_t)w * (size_t)ch);
        } else {
            for (int y = 0; y < ch; y++) {
                memcpy(m->yuv_u + y * w, src->data[1] + y * src->linesize[1], (size_t)w);
            }
        }
        m->yuv_dirty = 1;
        return 0;
    }

    /* Fast path 2: Direct YUV420P copy from software H.264 decoder */
    if (src->format == AV_PIX_FMT_YUV420P || src->format == AV_PIX_FMT_YUVJ420P) {
        for (int y = 0; y < h; y++) {
            memcpy(m->yuv_y + y * w, src->data[0] + y * src->linesize[0], (size_t)w);
        }
        int cw = (w + 1) / 2;
        int ch = (h + 1) / 2;
        for (int y = 0; y < ch; y++) {
            memcpy(m->yuv_u + y * cw, src->data[1] + y * src->linesize[1], (size_t)cw);
            memcpy(m->yuv_v + y * cw, src->data[2] + y * src->linesize[2], (size_t)cw);
        }
        m->yuv_dirty = 1;
        return 0;
    }

    if (!m->sws || m->sws_w != w || m->sws_h != h || m->sws_fmt != src->format) {
        m->sws = sws_getCachedContext(m->sws, w, h, (enum AVPixelFormat)src->format,
                                      w, h, AV_PIX_FMT_YUV420P, SWS_FAST_BILINEAR, NULL, NULL, NULL);
        m->sws_w = w;
        m->sws_h = h;
        m->sws_fmt = src->format;
    }
    if (!m->sws) return -1;

    uint8_t *dst_data[4] = {m->yuv_y, m->yuv_u, m->yuv_v, NULL};
    int dst_lines[4] = {w, (w + 1) / 2, (w + 1) / 2, 0};
    sws_scale(m->sws, (const uint8_t *const *)src->data, src->linesize, 0, h, dst_data, dst_lines);
    m->yuv_dirty = 1;
    return 0;
}

int ff_media_decode_video(FFMedia *m, const uint8_t *data, int len, int *needs_keyframe) {
    if (needs_keyframe) *needs_keyframe = 0;
    if (!m || !data || len < 2) return 0;

    int is_key = (data[0] == 1);

    pthread_mutex_lock(&m->video_mu);
    if (!m->dec || !m->sps || !m->pps) {
        if (needs_keyframe) *needs_keyframe = 1;
        pthread_mutex_unlock(&m->video_mu);
        return 0;
    }
    if (m->waiting_keyframe && !is_key) {
        if (needs_keyframe) *needs_keyframe = 1;
        pthread_mutex_unlock(&m->video_mu);
        return 0;
    }

    uint8_t *annexb = NULL;
    size_t alen = 0, acap = 0;
    if (is_key) {
        if (append_annexb(&annexb, &alen, &acap, m->sps, (size_t)m->sps_len) != 0 ||
            append_annexb(&annexb, &alen, &acap, m->pps, (size_t)m->pps_len) != 0) {
            free(annexb);
            pthread_mutex_unlock(&m->video_mu);
            return -1;
        }
    }

    int pos = 1;
    int nls = m->nal_len_size;
    while (pos + nls <= len) {
        uint32_t nlen = 0;
        for (int i = 0; i < nls; i++) {
            nlen = (nlen << 8) | data[pos + i];
        }
        pos += nls;
        if (nlen == 0 || pos + (int)nlen > len) break;
        if (append_annexb(&annexb, &alen, &acap, data + pos, nlen) != 0) {
            free(annexb);
            pthread_mutex_unlock(&m->video_mu);
            return -1;
        }
        pos += (int)nlen;
    }

    if (alen == 0) {
        free(annexb);
        pthread_mutex_unlock(&m->video_mu);
        return 0;
    }

    av_packet_unref(m->pkt);
    if (av_new_packet(m->pkt, (int)alen) == 0) {
        memcpy(m->pkt->data, annexb, alen);
        if (is_key) m->pkt->flags |= AV_PKT_FLAG_KEY;
    }
    free(annexb);

    int ret = avcodec_send_packet(m->dec, m->pkt);
    av_packet_unref(m->pkt);
    if (ret < 0) {
        m->decode_errors++;
        if (m->hw_accel_active && m->decode_errors >= 2) {
            /* Seamlessly fall back to multi-threaded CPU decoding if VA-API fails on this GPU. */
            init_decoder_locked(m, 0);
        }
        m->waiting_keyframe = 1;
        if (needs_keyframe) *needs_keyframe = 1;
        pthread_mutex_unlock(&m->video_mu);
        return -1;
    }

    int got_frame = 0;
    while (avcodec_receive_frame(m->dec, m->frame) == 0) {
        AVFrame *src = m->frame;
        if (m->frame->format == AV_PIX_FMT_VAAPI) {
            av_frame_unref(m->sw_frame);
            if (av_hwframe_transfer_data(m->sw_frame, m->frame, 0) == 0) {
                src = m->sw_frame;
            } else {
                init_decoder_locked(m, 0);
                m->waiting_keyframe = 1;
                if (needs_keyframe) *needs_keyframe = 1;
                av_frame_unref(m->frame);
                pthread_mutex_unlock(&m->video_mu);
                return -1;
            }
        }
        if (store_yuv_frame_locked(m, src) == 0) {
            got_frame = 1;
            m->waiting_keyframe = 0;
            m->decode_errors = 0;
        }
        av_frame_unref(m->frame);
    }

    if (needs_keyframe) *needs_keyframe = m->waiting_keyframe;
    pthread_mutex_unlock(&m->video_mu);
    return got_frame;
}

/* libpng in-memory reader */
typedef struct {
    const uint8_t *data;
    size_t len;
    size_t pos;
} PngMemReader;

static void png_mem_read(png_structp png_ptr, png_bytep out, png_size_t count) {
    PngMemReader *r = (PngMemReader *)png_get_io_ptr(png_ptr);
    if (!r || r->pos + count > r->len) {
        png_error(png_ptr, "truncated png");
        return;
    }
    memcpy(out, r->data + r->pos, count);
    r->pos += count;
}

static uint8_t *decode_png_rgba(const uint8_t *data, int len, int *out_w, int *out_h) {
    if (!data || len < 8 || png_sig_cmp(data, 0, 8) != 0) return NULL;
    png_structp png_ptr = png_create_read_struct(PNG_LIBPNG_VER_STRING, NULL, NULL, NULL);
    if (!png_ptr) return NULL;
    png_infop info_ptr = png_create_info_struct(png_ptr);
    if (!info_ptr) {
        png_destroy_read_struct(&png_ptr, NULL, NULL);
        return NULL;
    }
    uint8_t *pixels = NULL;
    png_bytep *rows = NULL;
    if (setjmp(png_jmpbuf(png_ptr))) {
        free(rows);
        free(pixels);
        png_destroy_read_struct(&png_ptr, &info_ptr, NULL);
        return NULL;
    }
    PngMemReader reader = {data, (size_t)len, 0};
    png_set_read_fn(png_ptr, &reader, png_mem_read);
    png_read_info(png_ptr, info_ptr);

    png_uint_32 w = png_get_image_width(png_ptr, info_ptr);
    png_uint_32 h = png_get_image_height(png_ptr, info_ptr);
    if (w < 1 || h < 1 || w > 512 || h > 512) {
        png_destroy_read_struct(&png_ptr, &info_ptr, NULL);
        return NULL;
    }
    int color_type = png_get_color_type(png_ptr, info_ptr);
    int bit_depth = png_get_bit_depth(png_ptr, info_ptr);
    if (bit_depth == 16) png_set_strip_16(png_ptr);
    if (color_type == PNG_COLOR_TYPE_PALETTE) png_set_palette_to_rgb(png_ptr);
    if (color_type == PNG_COLOR_TYPE_GRAY && bit_depth < 8) png_set_expand_gray_1_2_4_to_8(png_ptr);
    if (png_get_valid(png_ptr, info_ptr, PNG_INFO_tRNS)) png_set_tRNS_to_alpha(png_ptr);
    if (color_type == PNG_COLOR_TYPE_GRAY || color_type == PNG_COLOR_TYPE_GRAY_ALPHA) png_set_gray_to_rgb(png_ptr);
    if (color_type == PNG_COLOR_TYPE_RGB || color_type == PNG_COLOR_TYPE_GRAY || color_type == PNG_COLOR_TYPE_PALETTE) {
        png_set_filler(png_ptr, 0xFF, PNG_FILLER_AFTER);
    }
    png_read_update_info(png_ptr, info_ptr);

    pixels = (uint8_t *)malloc((size_t)w * (size_t)h * 4);
    rows = (png_bytep *)malloc((size_t)h * sizeof(png_bytep));
    if (!pixels || !rows) {
        free(rows);
        free(pixels);
        png_destroy_read_struct(&png_ptr, &info_ptr, NULL);
        return NULL;
    }
    for (png_uint_32 y = 0; y < h; y++) {
        rows[y] = pixels + y * w * 4;
    }
    png_read_image(png_ptr, rows);
    free(rows);
    png_destroy_read_struct(&png_ptr, &info_ptr, NULL);
    *out_w = (int)w;
    *out_h = (int)h;
    return pixels;
}

static void apply_pending_cursor(FFMedia *m) {
    uint8_t *png = NULL;
    int len = 0, scale = 1, hx = 0, hy = 0;

    pthread_mutex_lock(&m->ui_mu);
    if (m->cursor_dirty && m->pending_cursor_png && m->pending_cursor_len > 0) {
        png = m->pending_cursor_png;
        len = m->pending_cursor_len;
        scale = m->pending_cursor_scale;
        hx = m->pending_cursor_hx;
        hy = m->pending_cursor_hy;
        m->pending_cursor_png = NULL;
        m->pending_cursor_len = 0;
        m->cursor_dirty = 0;
    }
    pthread_mutex_unlock(&m->ui_mu);

    if (!png) return;

    int w = 0, h = 0;
    uint8_t *rgba = decode_png_rgba(png, len, &w, &h);
    free(png);
    if (!rgba) return;

    SDL_Surface *surf = SDL_CreateRGBSurfaceWithFormatFrom(rgba, w, h, 32, w * 4, SDL_PIXELFORMAT_RGBA32);
    if (surf) {
        /* Scale Retina 2x cursors cleanly to match desktop cursor scale */
        double dpi_scale = (m->win_w > 0 && m->out_w > m->win_w) ? (double)m->out_w / (double)m->win_w : 1.0;
        if (m->out_w >= 2560 && dpi_scale == 1.0) dpi_scale = 2.0;
        double ratio = dpi_scale / (double)(scale > 0 ? scale : 1);
        SDL_Surface *final_surf = surf;
        int fhx = hx, fhy = hy;
        if (fabs(ratio - 1.0) > 0.15) {
            int nw = (int)llround((double)w * ratio);
            int nh = (int)llround((double)h * ratio);
            if (nw < 8) nw = 8;
            if (nh < 8) nh = 8;
            if (nw > 256) nw = 256;
            if (nh > 256) nh = 256;
            SDL_Surface *scaled = SDL_CreateRGBSurfaceWithFormat(0, nw, nh, 32, SDL_PIXELFORMAT_RGBA32);
            if (scaled) {
                SDL_BlitScaled(surf, NULL, scaled, NULL);
                final_surf = scaled;
                fhx = (int)llround((double)hx * ratio);
                fhy = (int)llround((double)hy * ratio);
            }
        }
        if (fhx < 0) fhx = 0;
        if (fhy < 0) fhy = 0;
        if (fhx >= final_surf->w) fhx = final_surf->w - 1;
        if (fhy >= final_surf->h) fhy = final_surf->h - 1;

        SDL_Cursor *cur = SDL_CreateColorCursor(final_surf, fhx, fhy);
        if (cur) {
            if (m->remote_cursor) SDL_FreeCursor(m->remote_cursor);
            m->remote_cursor = cur;
            if (!m->selecting_screenshot && m->local_cursor_visible) {
                SDL_SetCursor(cur);
            }
        }
        if (final_surf != surf) SDL_FreeSurface(final_surf);
        SDL_FreeSurface(surf);
    }
    free(rgba);
}

static void render_pending_toast(FFMedia *m) {
    char text[512];
    int dur_ms = 0;

    pthread_mutex_lock(&m->ui_mu);
    if (!m->toast_dirty) {
        pthread_mutex_unlock(&m->ui_mu);
        return;
    }
    strncpy(text, m->pending_toast, sizeof(text) - 1);
    text[sizeof(text) - 1] = '\0';
    dur_ms = m->pending_toast_ms;
    m->toast_dirty = 0;
    pthread_mutex_unlock(&m->ui_mu);

    if (m->toast_tex) {
        SDL_DestroyTexture(m->toast_tex);
        m->toast_tex = NULL;
    }
    if (text[0] == '\0') {
        m->toast_until_ms = 0;
        return;
    }

    int pad_x = 24, pad_y = 12;
    cairo_surface_t *tmp = cairo_image_surface_create(CAIRO_FORMAT_ARGB32, 16, 16);
    cairo_t *tcr = cairo_create(tmp);
    PangoLayout *layout = pango_cairo_create_layout(tcr);
    PangoFontDescription *desc = pango_font_description_from_string("Sans Medium 15");
    pango_layout_set_font_description(layout, desc);
    pango_layout_set_text(layout, text, -1);
    int tw = 0, th = 0;
    pango_layout_get_pixel_size(layout, &tw, &th);
    g_object_unref(layout);
    cairo_destroy(tcr);
    cairo_surface_destroy(tmp);

    int w = tw + pad_x * 2;
    int h = th + pad_y * 2;
    if (w > 1200) w = 1200;
    if (h > 200) h = 200;

    cairo_surface_t *surf = cairo_image_surface_create(CAIRO_FORMAT_ARGB32, w, h);
    cairo_t *cr = cairo_create(surf);

    /* Rounded dark pill */
    double r = 10.0;
    cairo_new_sub_path(cr);
    cairo_arc(cr, w - r, r, r, -M_PI / 2.0, 0);
    cairo_arc(cr, w - r, h - r, r, 0, M_PI / 2.0);
    cairo_arc(cr, r, h - r, r, M_PI / 2.0, M_PI);
    cairo_arc(cr, r, r, r, M_PI, 3.0 * M_PI / 2.0);
    cairo_close_path(cr);
    cairo_set_source_rgba(cr, 0.08, 0.09, 0.12, 0.86);
    cairo_fill(cr);

    PangoLayout *draw_layout = pango_cairo_create_layout(cr);
    pango_layout_set_font_description(draw_layout, desc);
    pango_layout_set_text(draw_layout, text, -1);
    cairo_set_source_rgba(cr, 1.0, 1.0, 1.0, 1.0);
    cairo_move_to(cr, pad_x, pad_y);
    pango_cairo_show_layout(cr, draw_layout);

    g_object_unref(draw_layout);
    pango_font_description_free(desc);
    cairo_destroy(cr);
    cairo_surface_flush(surf);

    m->toast_tex = SDL_CreateTexture(m->renderer, SDL_PIXELFORMAT_ARGB8888, SDL_TEXTUREACCESS_STATIC, w, h);
    if (m->toast_tex) {
        SDL_SetTextureBlendMode(m->toast_tex, SDL_BLENDMODE_BLEND);
        SDL_UpdateTexture(m->toast_tex, NULL, cairo_image_surface_get_data(surf), cairo_image_surface_get_stride(surf));
        m->toast_w = w;
        m->toast_h = h;
        m->toast_until_ms = now_ms() + (uint64_t)(dur_ms > 0 ? dur_ms : 4000);
    }
    cairo_surface_destroy(surf);
}

int ff_media_needs_present(FFMedia *m) {
    if (!m) return 0;
    uint64_t t = now_ms();
    int need = m->redraw_needed || m->selecting_screenshot || (m->flash_until_ms > t);
    if (m->toast_tex && m->toast_until_ms > 0 && m->toast_until_ms <= t) {
        m->toast_until_ms = 0;
        need = 1;
    }
    if (!need) {
        pthread_mutex_lock(&m->video_mu);
        need = m->yuv_dirty;
        pthread_mutex_unlock(&m->video_mu);
    }
    if (!need) {
        pthread_mutex_lock(&m->ui_mu);
        need = m->cursor_dirty || m->toast_dirty || m->flash_requested;
        pthread_mutex_unlock(&m->ui_mu);
    }
    return need ? 1 : 0;
}

int ff_media_present(FFMedia *m, int force) {
    if (!m || !m->renderer) return -1;

    apply_pending_cursor(m);
    render_pending_toast(m);

    if (!force && !ff_media_needs_present(m)) {
        return 0;
    }
    m->redraw_needed = 0;

    pthread_mutex_lock(&m->ui_mu);
    if (m->flash_requested) {
        m->flash_requested = 0;
        m->flash_until_ms = now_ms() + 280;
    }
    int delayed = m->delayed;
    pthread_mutex_unlock(&m->ui_mu);

    pthread_mutex_lock(&m->video_mu);
    if (m->yuv_dirty && m->yuv_w > 0 && m->yuv_h > 0) {
        Uint32 want_fmt = m->yuv_is_nv12 ? SDL_PIXELFORMAT_NV12 : SDL_PIXELFORMAT_IYUV;
        if (!m->video_tex || m->tex_w != m->yuv_w || m->tex_h != m->yuv_h || m->tex_fmt != want_fmt) {
            if (m->video_tex) SDL_DestroyTexture(m->video_tex);
            m->video_tex = SDL_CreateTexture(m->renderer, want_fmt,
                                             SDL_TEXTUREACCESS_STREAMING, m->yuv_w, m->yuv_h);
            m->tex_w = m->yuv_w;
            m->tex_h = m->yuv_h;
            m->tex_fmt = want_fmt;
        }
        if (m->video_tex) {
            if (m->yuv_is_nv12) {
                SDL_UpdateNVTexture(m->video_tex, NULL,
                                    m->yuv_y, m->yuv_w,
                                    m->yuv_u, m->yuv_w);
            } else {
                SDL_UpdateYUVTexture(m->video_tex, NULL,
                                     m->yuv_y, m->yuv_w,
                                     m->yuv_u, (m->yuv_w + 1) / 2,
                                     m->yuv_v, (m->yuv_w + 1) / 2);
            }
        }
        m->yuv_dirty = 0;
    }
    pthread_mutex_unlock(&m->video_mu);

    compute_video_rect(m);

    SDL_SetRenderDrawColor(m->renderer, 0, 0, 0, 255);
    SDL_RenderClear(m->renderer);

    if (m->video_tex) {
        SDL_RenderCopy(m->renderer, m->video_tex, NULL, &m->video_rect);
    }

    /* Area screenshot selection overlay */
    if (m->selecting_screenshot) {
        SDL_SetRenderDrawColor(m->renderer, 0, 0, 0, 75);
        if (!m->drag_active) {
            SDL_RenderFillRect(m->renderer, &m->video_rect);
        } else {
            double minx = m->drag_x1 < m->drag_x2 ? m->drag_x1 : m->drag_x2;
            double maxx = m->drag_x1 > m->drag_x2 ? m->drag_x1 : m->drag_x2;
            double miny = m->drag_y1 < m->drag_y2 ? m->drag_y1 : m->drag_y2;
            double maxy = m->drag_y1 > m->drag_y2 ? m->drag_y1 : m->drag_y2;
            SDL_Rect sel = {
                m->video_rect.x + (int)llround(minx * m->video_rect.w),
                m->video_rect.y + (int)llround(miny * m->video_rect.h),
                (int)llround((maxx - minx) * m->video_rect.w),
                (int)llround((maxy - miny) * m->video_rect.h)
            };
            SDL_Rect top = {m->video_rect.x, m->video_rect.y, m->video_rect.w, sel.y - m->video_rect.y};
            SDL_Rect bot = {m->video_rect.x, sel.y + sel.h, m->video_rect.w, (m->video_rect.y + m->video_rect.h) - (sel.y + sel.h)};
            SDL_Rect left = {m->video_rect.x, sel.y, sel.x - m->video_rect.x, sel.h};
            SDL_Rect right = {sel.x + sel.w, sel.y, (m->video_rect.x + m->video_rect.w) - (sel.x + sel.w), sel.h};
            SDL_RenderFillRect(m->renderer, &top);
            SDL_RenderFillRect(m->renderer, &bot);
            SDL_RenderFillRect(m->renderer, &left);
            SDL_RenderFillRect(m->renderer, &right);
            SDL_SetRenderDrawColor(m->renderer, 255, 255, 255, 240);
            SDL_RenderDrawRect(m->renderer, &sel);
        }
    }

    /* White capture flash */
    uint64_t t = now_ms();
    if (m->flash_until_ms > t) {
        double frac = (double)(m->flash_until_ms - t) / 280.0;
        Uint8 alpha = (Uint8)(frac * 115.0);
        SDL_SetRenderDrawColor(m->renderer, 255, 255, 255, alpha);
        SDL_RenderFillRect(m->renderer, &m->video_rect);
    }

    /* Connection delay subtle amber border indicator */
    if (delayed) {
        SDL_SetRenderDrawColor(m->renderer, 245, 166, 35, 190);
        SDL_Rect bar = {m->video_rect.x, m->video_rect.y, m->video_rect.w, 4};
        SDL_RenderFillRect(m->renderer, &bar);
    }

    /* Korean UTF-8 toast pill */
    if (m->toast_tex && m->toast_until_ms > t) {
        SDL_Rect dst = {
            (m->out_w - m->toast_w) / 2,
            28,
            m->toast_w,
            m->toast_h
        };
        SDL_RenderCopy(m->renderer, m->toast_tex, NULL, &dst);
    }

    SDL_RenderPresent(m->renderer);
    return 0;
}

void ff_media_decode_audio(FFMedia *m, uint32_t seq, const uint8_t *data, int len) {
    if (!m || !data || len <= 0 || len > 8192) return;
    pthread_mutex_lock(&m->audio_mu);
    if (!m->opus || m->audio_dev == 0) {
        pthread_mutex_unlock(&m->audio_mu);
        return;
    }
    if (m->audio_seq_valid && seq != m->next_audio_seq) {
        opus_decoder_ctl(m->opus, OPUS_RESET_STATE);
    }
    m->audio_seq_valid = 1;
    m->next_audio_seq = seq + 1;

    if (SDL_GetQueuedAudioSize(m->audio_dev) > AUDIO_DROP_BYTES) {
        pthread_mutex_unlock(&m->audio_mu);
        return;
    }
    float pcm[AUDIO_MAX_FRAME_SAMPLES * AUDIO_CHANNELS];
    int samples = opus_decode_float(m->opus, data, len, pcm, AUDIO_MAX_FRAME_SAMPLES, 0);
    if (samples > 0) {
        SDL_QueueAudio(m->audio_dev, pcm, (Uint32)(samples * AUDIO_CHANNELS * sizeof(float)));
    }
    pthread_mutex_unlock(&m->audio_mu);
}

void ff_media_stop_audio(FFMedia *m) {
    if (!m) return;
    pthread_mutex_lock(&m->audio_mu);
    if (m->audio_dev != 0) SDL_ClearQueuedAudio(m->audio_dev);
    m->audio_seq_valid = 0;
    pthread_mutex_unlock(&m->audio_mu);
}

void ff_media_set_cursor(FFMedia *m, int scale, int hot_x, int hot_y, const uint8_t *png_data, int png_len) {
    if (!m || !png_data || png_len <= 0 || png_len > 32768) return;
    uint8_t *copy = (uint8_t *)malloc((size_t)png_len);
    if (!copy) return;
    memcpy(copy, png_data, (size_t)png_len);

    pthread_mutex_lock(&m->ui_mu);
    free(m->pending_cursor_png);
    m->pending_cursor_png = copy;
    m->pending_cursor_len = png_len;
    m->pending_cursor_scale = scale;
    m->pending_cursor_hx = hot_x;
    m->pending_cursor_hy = hot_y;
    m->cursor_dirty = 1;
    pthread_mutex_unlock(&m->ui_mu);
}

void ff_media_set_local_cursor_visible(FFMedia *m, int visible) {
    if (!m) return;
    m->local_cursor_visible = visible ? 1 : 0;
    SDL_ShowCursor(m->local_cursor_visible ? SDL_ENABLE : SDL_DISABLE);
}

void ff_media_toggle_fullscreen(FFMedia *m) {
    if (!m || !m->window) return;
    m->fullscreen = !m->fullscreen;
    SDL_SetWindowFullscreen(m->window, m->fullscreen ? SDL_WINDOW_FULLSCREEN_DESKTOP : 0);
    update_x11_grab(m, m->fullscreen);
}

void ff_media_set_selecting_screenshot(FFMedia *m, int selecting) {
    if (!m) return;
    m->selecting_screenshot = selecting ? 1 : 0;
    m->drag_active = 0;
    if (m->selecting_screenshot) {
        SDL_ShowCursor(SDL_ENABLE);
        if (m->crosshair_cursor) SDL_SetCursor(m->crosshair_cursor);
    } else {
        SDL_ShowCursor(m->local_cursor_visible ? SDL_ENABLE : SDL_DISABLE);
        if (m->remote_cursor) SDL_SetCursor(m->remote_cursor);
        else if (m->arrow_cursor) SDL_SetCursor(m->arrow_cursor);
    }
}

void ff_media_flash_capture(FFMedia *m) {
    if (!m) return;
    pthread_mutex_lock(&m->ui_mu);
    m->flash_requested = 1;
    pthread_mutex_unlock(&m->ui_mu);
}

void ff_media_show_toast(FFMedia *m, const char *utf8_text, int duration_ms) {
    if (!m || !utf8_text) return;
    pthread_mutex_lock(&m->ui_mu);
    strncpy(m->pending_toast, utf8_text, sizeof(m->pending_toast) - 1);
    m->pending_toast[sizeof(m->pending_toast) - 1] = '\0';
    m->pending_toast_ms = duration_ms;
    m->toast_dirty = 1;
    pthread_mutex_unlock(&m->ui_mu);
}

void ff_media_set_delayed(FFMedia *m, int delayed) {
    if (!m) return;
    pthread_mutex_lock(&m->ui_mu);
    m->delayed = delayed ? 1 : 0;
    pthread_mutex_unlock(&m->ui_mu);
}

void ff_media_get_geometry(FFMedia *m, int *local_w, int *local_h, int *vis_w, int *vis_h,
                           int *fills_screen, int *grabbed, int *hw_accel) {
    if (!m) return;
    *local_w = m->out_w;
    *local_h = m->out_h;
    *vis_w = m->video_rect.w;
    *vis_h = m->video_rect.h;
    *fills_screen = (m->fullscreen && abs(m->video_rect.w - m->out_w) <= 2 && abs(m->video_rect.h - m->out_h) <= 2) ? 1 : 0;
    *grabbed = m->x11_grabbed;
    pthread_mutex_lock(&m->video_mu);
    *hw_accel = m->hw_accel_active;
    pthread_mutex_unlock(&m->video_mu);
}

int ff_media_poll_event(FFMedia *m, FFEvent *out) {
    if (!m || !out) return 0;
    memset(out, 0, sizeof(*out));
    SDL_Event ev;
    while (SDL_PollEvent(&ev)) {
        switch (ev.type) {
        case SDL_QUIT:
            out->type = FF_EV_QUIT;
            return 1;

        case SDL_WINDOWEVENT:
            if (ev.window.event == SDL_WINDOWEVENT_CLOSE) {
                out->type = FF_EV_QUIT;
                return 1;
            }
            if (ev.window.event == SDL_WINDOWEVENT_FOCUS_GAINED) {
                m->window_focused = 1;
                update_x11_grab(m, 1);
            } else if (ev.window.event == SDL_WINDOWEVENT_FOCUS_LOST) {
                m->window_focused = 0;
                update_x11_grab(m, 0);
                out->type = FF_EV_FOCUS_LOST;
                return 1;
            } else if (ev.window.event == SDL_WINDOWEVENT_SIZE_CHANGED ||
                       ev.window.event == SDL_WINDOWEVENT_RESIZED ||
                       ev.window.event == SDL_WINDOWEVENT_EXPOSED) {
                compute_video_rect(m);
                m->redraw_needed = 1;
            }
            break;

        case SDL_KEYDOWN:
        case SDL_KEYUP:
            out->type = FF_EV_KEY;
            out->scancode = (int)ev.key.keysym.scancode;
            out->down = (ev.type == SDL_KEYDOWN) ? 1 : 0;
            out->repeat = ev.key.repeat ? 1 : 0;
            return 1;

        case SDL_MOUSEMOTION: {
            double nx = 0, ny = 0;
            int inside = map_window_point(m, ev.motion.x, ev.motion.y, &nx, &ny);
            if (m->selecting_screenshot) {
                if (m->drag_active) {
                    m->drag_x2 = nx;
                    m->drag_y2 = ny;
                }
                break;
            }
            out->type = FF_EV_MOUSE_MOVE;
            out->x = nx;
            out->y = ny;
            out->inside = inside;
            if (ev.motion.state & SDL_BUTTON_LMASK) out->button = 0;
            else if (ev.motion.state & SDL_BUTTON_RMASK) out->button = 1;
            else if (ev.motion.state & SDL_BUTTON_MMASK) out->button = 2;
            else out->button = -1;
            return 1;
        }

        case SDL_MOUSEBUTTONDOWN:
        case SDL_MOUSEBUTTONUP: {
            double nx = 0, ny = 0;
            int inside = map_window_point(m, ev.button.x, ev.button.y, &nx, &ny);
            int btn = 0;
            if (ev.button.button == SDL_BUTTON_RIGHT) btn = 1;
            else if (ev.button.button == SDL_BUTTON_MIDDLE) btn = 2;
            else if (ev.button.button == SDL_BUTTON_X1) btn = 3;
            else if (ev.button.button == SDL_BUTTON_X2) btn = 4;

            if (m->selecting_screenshot) {
                if (btn == 0 && ev.type == SDL_MOUSEBUTTONDOWN) {
                    m->drag_active = 1;
                    m->drag_x1 = nx;
                    m->drag_y1 = ny;
                    m->drag_x2 = nx;
                    m->drag_y2 = ny;
                } else if (btn == 0 && ev.type == SDL_MOUSEBUTTONUP && m->drag_active) {
                    m->drag_x2 = nx;
                    m->drag_y2 = ny;
                    ff_media_set_selecting_screenshot(m, 0);
                    out->type = FF_EV_SCREENSHOT_AREA;
                    out->x = m->drag_x1 < m->drag_x2 ? m->drag_x1 : m->drag_x2;
                    out->y = m->drag_y1 < m->drag_y2 ? m->drag_y1 : m->drag_y2;
                    out->x2 = m->drag_x1 > m->drag_x2 ? m->drag_x1 : m->drag_x2;
                    out->y2 = m->drag_y1 > m->drag_y2 ? m->drag_y1 : m->drag_y2;
                    return 1;
                }
                break;
            }
            out->type = FF_EV_MOUSE_BUTTON;
            out->down = (ev.type == SDL_MOUSEBUTTONDOWN) ? 1 : 0;
            out->button = btn;
            out->clicks = ev.button.clicks > 0 ? ev.button.clicks : 1;
            out->x = nx;
            out->y = ny;
            out->inside = inside;
            return 1;
        }

        case SDL_MOUSEWHEEL: {
            if (m->selecting_screenshot) break;
            int mx = 0, my = 0;
            SDL_GetMouseState(&mx, &my);
            double nx = 0, ny = 0;
            int inside = map_window_point(m, mx, my, &nx, &ny);
            double dx = ev.wheel.preciseX;
            double dy = ev.wheel.preciseY;
            if (ev.wheel.direction == SDL_MOUSEWHEEL_FLIPPED) {
                dx = -dx;
                dy = -dy;
            }
            out->type = FF_EV_MOUSE_WHEEL;
            out->x = nx;
            out->y = ny;
            out->x2 = -dx;
            out->y2 = dy;
            out->inside = inside;
            out->precise = (fabs(dx - round(dx)) > 0.01 || fabs(dy - round(dy)) > 0.01) ? 1 : 0;
            return 1;
        }
        }
    }
    return 0;
}

int ff_media_selftest(char *errbuf, size_t errlen) {
    /* 1. Verify FFmpeg H.264 decoder opens cleanly */
    const AVCodec *codec = avcodec_find_decoder(AV_CODEC_ID_H264);
    if (!codec) {
        snprintf(errbuf, errlen, "FFmpeg H.264 decoder unavailable");
        return -1;
    }
    AVCodecContext *ctx = avcodec_alloc_context3(codec);
    if (!ctx || avcodec_open2(ctx, codec, NULL) < 0) {
        if (ctx) avcodec_free_context(&ctx);
        snprintf(errbuf, errlen, "Failed to open FFmpeg H.264 decoder");
        return -1;
    }
    avcodec_free_context(&ctx);

    /* 2. Verify Opus 48 kHz stereo encode + decode round-trip */
    int err = 0;
    OpusEncoder *enc = opus_encoder_create(AUDIO_SAMPLE_RATE, AUDIO_CHANNELS, OPUS_APPLICATION_AUDIO, &err);
    OpusDecoder *dec = opus_decoder_create(AUDIO_SAMPLE_RATE, AUDIO_CHANNELS, &err);
    if (!enc || !dec) {
        if (enc) opus_encoder_destroy(enc);
        if (dec) opus_decoder_destroy(dec);
        snprintf(errbuf, errlen, "Opus init failed");
        return -1;
    }
    float in_pcm[960 * 2];
    for (int i = 0; i < 960; i++) {
        float v = 0.25f * sinf(2.0f * (float)M_PI * 440.0f * (float)i / 48000.0f);
        in_pcm[i * 2] = v;
        in_pcm[i * 2 + 1] = v;
    }
    uint8_t pkt[512];
    int nbytes = opus_encode_float(enc, in_pcm, 960, pkt, sizeof(pkt));
    float out_pcm[960 * 2];
    int nsamples = (nbytes > 0) ? opus_decode_float(dec, pkt, nbytes, out_pcm, 960, 0) : -1;
    opus_encoder_destroy(enc);
    opus_decoder_destroy(dec);
    if (nsamples != 960) {
        snprintf(errbuf, errlen, "Opus roundtrip failed (nbytes=%d nsamples=%d)", nbytes, nsamples);
        return -1;
    }

    /* 3. Verify libpng decode on a minimal 1x1 RGBA PNG */
    static const uint8_t tiny_png[] = {
        0x89,0x50,0x4E,0x47,0x0D,0x0A,0x1A,0x0A,0x00,0x00,0x00,0x0D,0x49,0x48,0x44,0x52,
        0x00,0x00,0x00,0x01,0x00,0x00,0x00,0x01,0x08,0x06,0x00,0x00,0x00,0x1F,0x15,0xC4,
        0x89,0x00,0x00,0x00,0x0D,0x49,0x44,0x41,0x54,0x78,0x9C,0x63,0xF8,0xCF,0xC0,0xF0,
        0x1F,0x00,0x05,0x00,0x01,0xFF,0x89,0x99,0x3D,0x1D,0x00,0x00,0x00,0x00,0x49,0x45,
        0x4E,0x44,0xAE,0x42,0x60,0x82
    };
    int pw = 0, ph = 0;
    uint8_t *rgba = decode_png_rgba(tiny_png, (int)sizeof(tiny_png), &pw, &ph);
    if (!rgba || pw != 1 || ph != 1) {
        free(rgba);
        snprintf(errbuf, errlen, "libpng RGBA decode failed");
        return -1;
    }
    free(rgba);
    return 0;
}
