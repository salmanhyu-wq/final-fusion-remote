#ifndef FINAL_FUSION_MEDIA_H
#define FINAL_FUSION_MEDIA_H

#include <stdint.h>
#include <stddef.h>

typedef struct FFMedia FFMedia;

// Event types returned from ff_media_poll_event
enum {
    FF_EV_NONE = 0,
    FF_EV_QUIT = 1,
    FF_EV_KEY = 2,
    FF_EV_MOUSE_MOVE = 3,
    FF_EV_MOUSE_BUTTON = 4,
    FF_EV_MOUSE_WHEEL = 5,
    FF_EV_FOCUS_LOST = 6,
    FF_EV_SCREENSHOT_AREA = 7
};

typedef struct {
    int type;
    int scancode;
    int down;
    int repeat;
    int button;      // 0=left, 1=right, 2=middle
    int clicks;
    double x;        // normalized [0..1] over displayed video rect (or wheel x)
    double y;        // normalized [0..1] over displayed video rect (or wheel y)
    double x2;       // screenshot region end x
    double y2;       // screenshot region end y
    int inside;      // 1 if pointer is inside displayed video rect
    int precise;     // 1 if precise wheel delta available
} FFEvent;

// Query primary monitor logical & physical (HiDPI) pixel dimensions without keeping a window open.
int ff_media_query_screen(int *logical_w, int *logical_h, int *physical_w, int *physical_h);

// Create fullscreen or windowed SDL2 + FFmpeg + Opus viewer.
FFMedia *ff_media_create(const char *title, int fullscreen, int grab_shortcuts, int enable_audio, double screen_margin);
void ff_media_destroy(FFMedia *m);

// Video stream configuration & decoding
int ff_media_set_format(FFMedia *m, const uint8_t *data, int len);
int ff_media_decode_video(FFMedia *m, const uint8_t *data, int len, int *needs_keyframe);
int ff_media_present(FFMedia *m, int force);
int ff_media_needs_present(FFMedia *m);

// Audio decoding (48 kHz stereo Opus)
void ff_media_decode_audio(FFMedia *m, uint32_t seq, const uint8_t *data, int len);
void ff_media_stop_audio(FFMedia *m);

// Remote PNG cursor shape
void ff_media_set_cursor(FFMedia *m, int scale, int hot_x, int hot_y, const uint8_t *png_data, int png_len);
void ff_media_set_local_cursor_visible(FFMedia *m, int visible);

// Fullscreen, keyboard grab, screenshot area selector, toast & capture flash
void ff_media_toggle_fullscreen(FFMedia *m);
void ff_media_set_selecting_screenshot(FFMedia *m, int selecting);
void ff_media_flash_capture(FFMedia *m);
void ff_media_show_toast(FFMedia *m, const char *utf8_text, int duration_ms);
void ff_media_set_delayed(FFMedia *m, int delayed);

// Diagnostics
void ff_media_get_geometry(FFMedia *m, int *local_w, int *local_h, int *vis_w, int *vis_h,
                           int *fills_screen, int *grabbed, int *hw_accel);

// Poll next SDL2 event (must be called on the main thread that created FFMedia)
int ff_media_poll_event(FFMedia *m, FFEvent *out);

// Built-in headless self-test for FFmpeg H.264, Opus, and libpng
int ff_media_selftest(char *errbuf, size_t errlen);

#endif
