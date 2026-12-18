#include "ui_gtk.h"

#include <gtk/gtk.h>
#include <stdlib.h>
#include <string.h>

static GtkWidget *g_window = NULL;
static GtkWidget *g_status_label = NULL;
static GtkWidget *g_code_box = NULL;
static GtkWidget *g_code_label = NULL;
static GtkWidget *g_connect_btn = NULL;
static GtkWidget *g_disconnect_btn = NULL;
static GtkWidget *g_update_btn = NULL;
static GtkWidget *g_res_combo = NULL;
static GtkWidget *g_border_combo = NULL;
static GtkWidget *g_kb_combo = NULL;
static GtkWidget *g_chk_audio = NULL;
static GtkWidget *g_chk_clip = NULL;
static GtkWidget *g_chk_grab = NULL;
static GtkWidget *g_chk_trackpad = NULL;
static GtkWidget *g_chk_fullscreen = NULL;
static GtkWidget *g_chk_diag = NULL;
static GtkWidget *g_chk_tuning = NULL;
static GtkWidget *g_chk_autoreconn = NULL;
static int g_korean = 0;
static int g_suppress_change = 0;

static const char *T(const char *ko, const char *en) {
    return g_korean ? ko : en;
}

static FFUISettings collect_settings(void) {
    FFUISettings s;
    memset(&s, 0, sizeof(s));
    s.resolution = gtk_combo_box_get_active(GTK_COMBO_BOX(g_res_combo));
    if (s.resolution < 0 || s.resolution > 3) s.resolution = 1;
    s.screen_border = gtk_combo_box_get_active(GTK_COMBO_BOX(g_border_combo)) == 1 ? 1 : 0;
    s.keyboard_idx = gtk_combo_box_get_active(GTK_COMBO_BOX(g_kb_combo));
    if (s.keyboard_idx < 0 || s.keyboard_idx > 2) s.keyboard_idx = 0;
    s.plays_audio = gtk_toggle_button_get_active(GTK_TOGGLE_BUTTON(g_chk_audio)) ? 1 : 0;
    s.shares_clipboard = gtk_toggle_button_get_active(GTK_TOGGLE_BUTTON(g_chk_clip)) ? 1 : 0;
    s.grab_shortcuts = gtk_toggle_button_get_active(GTK_TOGGLE_BUTTON(g_chk_grab)) ? 1 : 0;
    s.trackpad_gestures = gtk_toggle_button_get_active(GTK_TOGGLE_BUTTON(g_chk_trackpad)) ? 1 : 0;
    s.fullscreen = gtk_toggle_button_get_active(GTK_TOGGLE_BUTTON(g_chk_fullscreen)) ? 1 : 0;
    s.diagnostics = gtk_toggle_button_get_active(GTK_TOGGLE_BUTTON(g_chk_diag)) ? 1 : 0;
    s.remote_tuning = gtk_toggle_button_get_active(GTK_TOGGLE_BUTTON(g_chk_tuning)) ? 1 : 0;
    s.auto_reconnect = gtk_toggle_button_get_active(GTK_TOGGLE_BUTTON(g_chk_autoreconn)) ? 1 : 0;
    return s;
}

static void on_any_setting_changed(GtkWidget *w, gpointer data) {
    (void)w; (void)data;
    if (g_suppress_change) return;
    goOnSettingsChanged(collect_settings());
}

static void on_connect_clicked(GtkButton *btn, gpointer data) {
    (void)btn; (void)data;
    goOnConnectClicked(collect_settings());
}

static void on_disconnect_clicked(GtkButton *btn, gpointer data) {
    (void)btn; (void)data;
    goOnDisconnectClicked();
}

static void on_update_clicked(GtkButton *btn, gpointer data) {
    (void)btn; (void)data;
    goOnCheckUpdateClicked();
}

static void on_copy_help_clicked(GtkButton *btn, gpointer data) {
    (void)btn; (void)data;
    goOnCopyHelpClicked();
}

static void on_window_destroy(GtkWidget *w, gpointer data) {
    (void)w; (void)data;
    goOnWindowClosed();
    gtk_main_quit();
}

typedef struct {
    char *text;
    char *tone;
} StatusMsg;

static gboolean idle_set_status(gpointer data) {
    StatusMsg *m = (StatusMsg *)data;
    if (g_status_label && m->text) {
        gtk_label_set_text(GTK_LABEL(g_status_label), m->text);
    }
    free(m->text);
    free(m->tone);
    free(m);
    return G_SOURCE_REMOVE;
}

void ff_gtk_set_status(const char *status, const char *tone) {
    StatusMsg *m = (StatusMsg *)calloc(1, sizeof(StatusMsg));
    m->text = status ? strdup(status) : strdup("");
    m->tone = tone ? strdup(tone) : strdup("idle");
    g_idle_add(idle_set_status, m);
}

static gboolean idle_set_code(gpointer data) {
    char *code = (char *)data;
    if (g_code_box && g_code_label) {
        if (code && code[0] != '\0') {
            char markup[256];
            snprintf(markup, sizeof(markup),
                     "<span size='xx-large' weight='bold' foreground='#8C6BFA' letter_spacing='5120'>%s</span>", code);
            gtk_label_set_markup(GTK_LABEL(g_code_label), markup);
            gtk_widget_show_all(g_code_box);
        } else {
            gtk_widget_hide(g_code_box);
        }
    }
    free(code);
    return G_SOURCE_REMOVE;
}

void ff_gtk_set_pairing_code(const char *code) {
    g_idle_add(idle_set_code, code ? strdup(code) : strdup(""));
}

static gboolean idle_set_active(gpointer data) {
    int active = GPOINTER_TO_INT(data);
    if (g_connect_btn) gtk_widget_set_sensitive(g_connect_btn, !active);
    if (g_disconnect_btn) gtk_widget_set_sensitive(g_disconnect_btn, active);
    if (g_update_btn) gtk_widget_set_sensitive(g_update_btn, !active);
    if (g_res_combo) gtk_widget_set_sensitive(g_res_combo, !active);
    if (g_border_combo) gtk_widget_set_sensitive(g_border_combo, !active);
    if (g_kb_combo) gtk_widget_set_sensitive(g_kb_combo, !active);
    if (g_chk_audio) gtk_widget_set_sensitive(g_chk_audio, !active);
    if (g_chk_clip) gtk_widget_set_sensitive(g_chk_clip, !active);
    if (g_chk_grab) gtk_widget_set_sensitive(g_chk_grab, !active);
    if (g_chk_trackpad) gtk_widget_set_sensitive(g_chk_trackpad, !active);
    if (g_chk_fullscreen) gtk_widget_set_sensitive(g_chk_fullscreen, !active);
    if (!active && g_window) {
        gtk_window_present(GTK_WINDOW(g_window));
    }
    return G_SOURCE_REMOVE;
}

void ff_gtk_set_connected_state(int active) {
    g_idle_add(idle_set_active, GINT_TO_POINTER(active ? 1 : 0));
}

static gboolean idle_set_resolution(gpointer data) {
    int res = GPOINTER_TO_INT(data);
    if (g_res_combo && res >= 0 && res <= 3) {
        g_suppress_change = 1;
        gtk_combo_box_set_active(GTK_COMBO_BOX(g_res_combo), res);
        g_suppress_change = 0;
    }
    return G_SOURCE_REMOVE;
}

void ff_gtk_set_resolution(int resolution) {
    g_idle_add(idle_set_resolution, GINT_TO_POINTER(resolution));
}

static gboolean idle_auto_connect(gpointer data) {
    (void)data;
    goOnConnectClicked(collect_settings());
    return G_SOURCE_REMOVE;
}

static void apply_final_fusion_css(void) {
    /* Palette matching Design.swift (Final Fusion Violet #613DC2 / #8C6BFA + soft card surfaces) */
    const char *css =
        ".ff-card { "
        "  border-radius: 12px; "
        "  padding: 14px 16px; "
        "  border: 1px solid alpha(@theme_fg_color, 0.12); "
        "  background-color: alpha(@theme_fg_color, 0.045); "
        "} "
        ".ff-card-featured { "
        "  border-radius: 12px; "
        "  padding: 16px; "
        "  border: 1px solid alpha(#8C6BFA, 0.40); "
        "  background-color: alpha(#613DC2, 0.08); "
        "} "
        ".ff-card-title { font-weight: 700; font-size: 14px; } "
        ".ff-subtitle { opacity: 0.70; font-size: 13px; } "
        ".ff-hint { opacity: 0.68; font-size: 12px; } "
        ".ff-version { opacity: 0.55; font-size: 12px; font-family: monospace; } "
        ".ff-primary { "
        "  background-image: none; "
        "  background-color: #613DC2; "
        "  color: #FFFFFF; "
        "  border-radius: 8px; "
        "  font-weight: 700; "
        "  padding: 8px 18px; "
        "  border: none; "
        "} "
        ".ff-primary:hover { background-color: #7450D8; } "
        ".ff-primary:disabled { opacity: 0.45; } "
        ".ff-secondary { border-radius: 8px; padding: 8px 14px; } "
        ".ff-code-card { "
        "  border-radius: 10px; "
        "  padding: 10px 14px; "
        "  background-color: alpha(#8C6BFA, 0.14); "
        "  border: 1px solid alpha(#8C6BFA, 0.45); "
        "} ";
    GtkCssProvider *provider = gtk_css_provider_new();
    gtk_css_provider_load_from_data(provider, css, -1, NULL);
    gtk_style_context_add_provider_for_screen(gdk_screen_get_default(),
                                              GTK_STYLE_PROVIDER(provider),
                                              GTK_STYLE_PROVIDER_PRIORITY_APPLICATION);
    g_object_unref(provider);
}

static GtkWidget *make_card(const char *title, int featured, GtkWidget **out_box) {
    GtkWidget *box = gtk_box_new(GTK_ORIENTATION_VERTICAL, 10);
    gtk_style_context_add_class(gtk_widget_get_style_context(box), featured ? "ff-card-featured" : "ff-card");
    GtkWidget *lbl = gtk_label_new(title);
    gtk_style_context_add_class(gtk_widget_get_style_context(lbl), "ff-card-title");
    gtk_widget_set_halign(lbl, GTK_ALIGN_START);
    gtk_box_pack_start(GTK_BOX(box), lbl, FALSE, FALSE, 0);
    *out_box = box;
    return box;
}

static GtkWidget *make_hint(const char *text) {
    GtkWidget *lbl = gtk_label_new(text);
    gtk_style_context_add_class(gtk_widget_get_style_context(lbl), "ff-hint");
    gtk_label_set_line_wrap(GTK_LABEL(lbl), TRUE);
    gtk_label_set_xalign(GTK_LABEL(lbl), 0.0f);
    gtk_widget_set_halign(lbl, GTK_ALIGN_START);
    return lbl;
}

void ff_gtk_run(int korean, const char *version, const char *icon_path, const char *detected_kb,
                const FFUISettings *initial, int auto_connect) {
    g_korean = korean ? 1 : 0;
    int argc = 0;
    char **argv = NULL;
    gtk_init(&argc, &argv);
    apply_final_fusion_css();

    g_window = gtk_window_new(GTK_WINDOW_TOPLEVEL);
    gtk_window_set_title(GTK_WINDOW(g_window), T("파이널 퓨전 받기", "Final Fusion Viewer"));
    gtk_window_set_default_size(GTK_WINDOW(g_window), 610, 680);
    gtk_window_set_position(GTK_WINDOW(g_window), GTK_WIN_POS_CENTER);
    if (icon_path && icon_path[0] != '\0') {
        gtk_window_set_icon_from_file(GTK_WINDOW(g_window), icon_path, NULL);
    }
    g_signal_connect(g_window, "destroy", G_CALLBACK(on_window_destroy), NULL);

    GtkWidget *scroll = gtk_scrolled_window_new(NULL, NULL);
    gtk_scrolled_window_set_policy(GTK_SCROLLED_WINDOW(scroll), GTK_POLICY_NEVER, GTK_POLICY_AUTOMATIC);
    gtk_container_add(GTK_CONTAINER(g_window), scroll);

    GtkWidget *root = gtk_box_new(GTK_ORIENTATION_VERTICAL, 14);
    gtk_container_set_border_width(GTK_CONTAINER(root), 20);
    gtk_container_add(GTK_CONTAINER(scroll), root);

    /* Header matching main.swift header() */
    GtkWidget *header = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 12);
    if (icon_path && icon_path[0] != '\0') {
        GdkPixbuf *pb = gdk_pixbuf_new_from_file_at_scale(icon_path, 46, 46, TRUE, NULL);
        if (pb) {
            GtkWidget *img = gtk_image_new_from_pixbuf(pb);
            g_object_unref(pb);
            gtk_box_pack_start(GTK_BOX(header), img, FALSE, FALSE, 0);
        }
    }
    GtkWidget *words = gtk_box_new(GTK_ORIENTATION_VERTICAL, 2);
    char title_markup[256];
    snprintf(title_markup, sizeof(title_markup), "<span size='x-large' weight='bold'>%s</span>",
             T("파이널 퓨전 받기", "Final Fusion Viewer"));
    GtkWidget *title_lbl = gtk_label_new(NULL);
    gtk_label_set_markup(GTK_LABEL(title_lbl), title_markup);
    gtk_widget_set_halign(title_lbl, GTK_ALIGN_START);
    GtkWidget *sub_lbl = gtk_label_new(T(
        "멀리 있는 맥을 이 컴퓨터에서 그대로 써요",
        "Use your Mac from this computer"
    ));
    gtk_style_context_add_class(gtk_widget_get_style_context(sub_lbl), "ff-subtitle");
    gtk_widget_set_halign(sub_lbl, GTK_ALIGN_START);
    gtk_box_pack_start(GTK_BOX(words), title_lbl, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(words), sub_lbl, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(header), words, TRUE, TRUE, 0);

    char ver_str[64];
    snprintf(ver_str, sizeof(ver_str), "v%s", version ? version : "");
    GtkWidget *ver_lbl = gtk_label_new(ver_str);
    gtk_style_context_add_class(gtk_widget_get_style_context(ver_lbl), "ff-version");
    gtk_widget_set_valign(ver_lbl, GTK_ALIGN_CENTER);
    gtk_box_pack_end(GTK_BOX(header), ver_lbl, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(root), header, FALSE, FALSE, 0);

    /* Card 1: 연결 (Connection) */
    GtkWidget *conn_box = NULL;
    gtk_box_pack_start(GTK_BOX(root), make_card(T("연결", "Connection"), 1, &conn_box), FALSE, FALSE, 0);

    g_status_label = gtk_label_new(T("연결할 준비가 됐어요.", "Ready to connect."));
    gtk_label_set_line_wrap(GTK_LABEL(g_status_label), TRUE);
    gtk_label_set_xalign(GTK_LABEL(g_status_label), 0.0f);
    gtk_widget_set_halign(g_status_label, GTK_ALIGN_START);
    gtk_box_pack_start(GTK_BOX(conn_box), g_status_label, FALSE, FALSE, 0);

    g_code_box = gtk_box_new(GTK_ORIENTATION_VERTICAL, 4);
    gtk_style_context_add_class(gtk_widget_get_style_context(g_code_box), "ff-code-card");
    GtkWidget *code_hint = gtk_label_new(T("보내는 맥 ‘③ 첫 연결’ 칸에 아래 6자리 번호를 입력하고 ‘허용’을 누르세요:", "Enter this 6-digit code under “③ First connection” on the host Mac:"));
    gtk_label_set_line_wrap(GTK_LABEL(code_hint), TRUE);
    gtk_widget_set_halign(code_hint, GTK_ALIGN_START);
    g_code_label = gtk_label_new("");
    gtk_label_set_selectable(GTK_LABEL(g_code_label), TRUE);
    gtk_widget_set_halign(g_code_label, GTK_ALIGN_START);
    gtk_box_pack_start(GTK_BOX(g_code_box), code_hint, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(g_code_box), g_code_label, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(conn_box), g_code_box, FALSE, FALSE, 0);

    GtkWidget *btn_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 10);
    g_connect_btn = gtk_button_new_with_label(T("  연결하기  ", "  Connect  "));
    g_disconnect_btn = gtk_button_new_with_label(T("  취소  ", "  Cancel  "));
    gtk_style_context_add_class(gtk_widget_get_style_context(g_connect_btn), "ff-primary");
    gtk_style_context_add_class(gtk_widget_get_style_context(g_disconnect_btn), "ff-secondary");
    gtk_widget_set_sensitive(g_disconnect_btn, FALSE);
    g_signal_connect(g_connect_btn, "clicked", G_CALLBACK(on_connect_clicked), NULL);
    g_signal_connect(g_disconnect_btn, "clicked", G_CALLBACK(on_disconnect_clicked), NULL);
    gtk_box_pack_start(GTK_BOX(btn_row), g_connect_btn, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(btn_row), g_disconnect_btn, FALSE, FALSE, 0);
    g_update_btn = gtk_button_new_with_label(T("  DIY 업데이트 확인  ", "  Check for DIY update  "));
    gtk_style_context_add_class(gtk_widget_get_style_context(g_update_btn), "ff-secondary");
    g_signal_connect(g_update_btn, "clicked", G_CALLBACK(on_update_clicked), NULL);
    gtk_box_pack_start(GTK_BOX(btn_row), g_update_btn, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(conn_box), btn_row, FALSE, FALSE, 2);

    gtk_box_pack_start(GTK_BOX(conn_box), make_hint(T(
        "보내는 맥에서 ‘보내기 시작’을 누른 뒤 연결하세요. 첫 연결 때는 6자리 번호가 나와요.",
        "Click “Start sharing” on the host Mac, then connect. A 6-digit code appears the first time."
    )), FALSE, FALSE, 0);

    /* Card 2: 화면 (Display) */
    GtkWidget *disp_box = NULL;
    gtk_box_pack_start(GTK_BOX(root), make_card(T("화면", "Display"), 0, &disp_box), FALSE, FALSE, 0);

    GtkWidget *grid = gtk_grid_new();
    gtk_grid_set_row_spacing(GTK_GRID(grid), 8);
    gtk_grid_set_column_spacing(GTK_GRID(grid), 12);
    gtk_box_pack_start(GTK_BOX(disp_box), grid, FALSE, FALSE, 0);

    GtkWidget *res_lbl = gtk_label_new(T("화질", "Quality"));
    gtk_widget_set_halign(res_lbl, GTK_ALIGN_START);
    g_res_combo = gtk_combo_box_text_new();
    gtk_combo_box_text_append_text(GTK_COMBO_BOX_TEXT(g_res_combo), T("낮음 (60fps)", "Low (60 fps)"));
    gtk_combo_box_text_append_text(GTK_COMBO_BOX_TEXT(g_res_combo), T("중간 (60fps · 기본)", "Medium (60 fps · default)"));
    gtk_combo_box_text_append_text(GTK_COMBO_BOX_TEXT(g_res_combo), T("높음 (60fps)", "High (60 fps)"));
    gtk_combo_box_text_append_text(GTK_COMBO_BOX_TEXT(g_res_combo), T("원본 화질 (바로 연결 · 30fps 초선명)", "Full quality (direct · 30 fps sharp)"));
    gtk_widget_set_hexpand(g_res_combo, TRUE);
    gtk_grid_attach(GTK_GRID(grid), res_lbl, 0, 0, 1, 1);
    gtk_grid_attach(GTK_GRID(grid), g_res_combo, 1, 0, 1, 1);

    GtkWidget *size_lbl = gtk_label_new(T("크기", "Size"));
    gtk_widget_set_halign(size_lbl, GTK_ALIGN_START);
    g_border_combo = gtk_combo_box_text_new();
    gtk_combo_box_text_append_text(GTK_COMBO_BOX_TEXT(g_border_combo), T("화면 꽉 채우기", "Fill screen"));
    gtk_combo_box_text_append_text(GTK_COMBO_BOX_TEXT(g_border_combo), T("테두리 조금 남기기", "Leave a small border"));
    gtk_widget_set_hexpand(g_border_combo, TRUE);
    gtk_grid_attach(GTK_GRID(grid), size_lbl, 0, 1, 1, 1);
    gtk_grid_attach(GTK_GRID(grid), g_border_combo, 1, 1, 1, 1);

    GtkWidget *kb_lbl = gtk_label_new(T("키보드", "Keyboard"));
    gtk_widget_set_halign(kb_lbl, GTK_ALIGN_START);
    g_kb_combo = gtk_combo_box_text_new();
    char auto_kb[128];
    int is_mac_hw = (detected_kb && strcmp(detected_kb, "mac") == 0);
    snprintf(auto_kb, sizeof(auto_kb), "%s · %s",
             T("자동", "Auto"),
             is_mac_hw ? T("맥 키보드", "Mac keyboard") : T("PC 키보드", "PC keyboard"));
    gtk_combo_box_text_append_text(GTK_COMBO_BOX_TEXT(g_kb_combo), auto_kb);
    gtk_combo_box_text_append_text(GTK_COMBO_BOX_TEXT(g_kb_combo), T("맥 키보드 (⌘ = Command 자리)", "Mac keyboard (⌘ = Super)"));
    gtk_combo_box_text_append_text(GTK_COMBO_BOX_TEXT(g_kb_combo), T("PC 키보드 (Ctrl·Win·Alt 순서)", "PC keyboard (Ctrl·Win·Alt order)"));
    gtk_widget_set_hexpand(g_kb_combo, TRUE);
    gtk_grid_attach(GTK_GRID(grid), kb_lbl, 0, 2, 1, 1);
    gtk_grid_attach(GTK_GRID(grid), g_kb_combo, 1, 2, 1, 1);

    gtk_box_pack_start(GTK_BOX(disp_box), make_hint(T(
        "부드러운 움직임은 ‘중간·높음(60fps)’, 글씨 초선명은 ‘원본 화질(30fps)’을 고르세요. (맥 받는 앱과 동일한 기준이에요.)",
        "Choose Medium/High for smooth 60 fps, or Full quality for sharpest 30 fps text (same as Mac viewer)."
    )), FALSE, FALSE, 0);

    /* Card 3: 옵션 (Options) — matching Mac receiverPage() */
    GtkWidget *opt_box = NULL;
    gtk_box_pack_start(GTK_BOX(root), make_card(T("옵션", "Options"), 0, &opt_box), FALSE, FALSE, 0);

    g_chk_audio = gtk_check_button_new_with_label(T("보내는 맥의 소리 듣기 (Opus 스테레오)", "Hear the host Mac's sound (Opus stereo)"));
    g_chk_clip = gtk_check_button_new_with_label(T("클립보드 공유 (글 · 사진 · 파일 최대 200MB)", "Clipboard sharing (text, images, files up to 200 MB)"));
    g_chk_grab = gtk_check_button_new_with_label(T("단축키 가로채기 (⌘+Tab · ⌘+Space · ⌘⇧3/4 · Caps Lock 한/영)", "Capture Mac shortcuts (⌘+Tab, ⌘+Space, ⌘⇧3/4, Caps Lock)"));
    g_chk_trackpad = gtk_check_button_new_with_label(T("맥북 트랙패드 멀티터치 제스처 (3·4손가락 · 핀치 줌)", "MacBook multi-touch trackpad gestures (3/4-finger, pinch)"));
    g_chk_fullscreen = gtk_check_button_new_with_label(T("전체 화면으로 시작", "Start in full screen"));
    g_chk_diag = gtk_check_button_new_with_label(T("연결 상태 보내기", "Send connection stats to host Mac"));
    g_chk_tuning = gtk_check_button_new_with_label(T("보내는 맥이 화질을 바꿀 수 있게 허용", "Let the host Mac adjust quality"));
    g_chk_autoreconn = gtk_check_button_new_with_label(T("잠자기 해제 · 연결 끊김 시 자동 재연결", "Auto-reconnect on wake or disconnect"));

    gtk_box_pack_start(GTK_BOX(opt_box), g_chk_audio, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(opt_box), g_chk_clip, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(opt_box), g_chk_grab, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(opt_box), g_chk_trackpad, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(opt_box), g_chk_fullscreen, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(opt_box), g_chk_diag, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(opt_box), g_chk_tuning, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(opt_box), g_chk_autoreconn, FALSE, FALSE, 0);

    /* Apply initial values */
    g_suppress_change = 1;
    gtk_combo_box_set_active(GTK_COMBO_BOX(g_res_combo), initial->resolution);
    gtk_combo_box_set_active(GTK_COMBO_BOX(g_border_combo), initial->screen_border ? 1 : 0);
    gtk_combo_box_set_active(GTK_COMBO_BOX(g_kb_combo), initial->keyboard_idx);
    gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(g_chk_audio), initial->plays_audio);
    gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(g_chk_clip), initial->shares_clipboard);
    gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(g_chk_grab), initial->grab_shortcuts);
    gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(g_chk_trackpad), initial->trackpad_gestures);
    gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(g_chk_fullscreen), initial->fullscreen);
    gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(g_chk_diag), initial->diagnostics);
    gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(g_chk_tuning), initial->remote_tuning);
    gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(g_chk_autoreconn), initial->auto_reconnect);
    g_suppress_change = 0;

    g_signal_connect(g_res_combo, "changed", G_CALLBACK(on_any_setting_changed), NULL);
    g_signal_connect(g_border_combo, "changed", G_CALLBACK(on_any_setting_changed), NULL);
    g_signal_connect(g_kb_combo, "changed", G_CALLBACK(on_any_setting_changed), NULL);
    g_signal_connect(g_chk_audio, "toggled", G_CALLBACK(on_any_setting_changed), NULL);
    g_signal_connect(g_chk_clip, "toggled", G_CALLBACK(on_any_setting_changed), NULL);
    g_signal_connect(g_chk_grab, "toggled", G_CALLBACK(on_any_setting_changed), NULL);
    g_signal_connect(g_chk_trackpad, "toggled", G_CALLBACK(on_any_setting_changed), NULL);
    g_signal_connect(g_chk_fullscreen, "toggled", G_CALLBACK(on_any_setting_changed), NULL);
    g_signal_connect(g_chk_diag, "toggled", G_CALLBACK(on_any_setting_changed), NULL);
    g_signal_connect(g_chk_tuning, "toggled", G_CALLBACK(on_any_setting_changed), NULL);
    g_signal_connect(g_chk_autoreconn, "toggled", G_CALLBACK(on_any_setting_changed), NULL);

    /* Footer: Copy Help button + safe exit key hint (matching main.swift) */
    GtkWidget *foot_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 10);
    GtkWidget *help_btn = gtk_button_new_with_label(T("도움말 복사", "Copy help"));
    gtk_style_context_add_class(gtk_widget_get_style_context(help_btn), "ff-secondary");
    g_signal_connect(help_btn, "clicked", G_CALLBACK(on_copy_help_clicked), NULL);
    gtk_box_pack_start(GTK_BOX(foot_row), help_btn, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(root), foot_row, FALSE, FALSE, 0);

    gtk_box_pack_start(GTK_BOX(root), make_hint(T(
        "원격 화면에서 설정으로 돌아오기: Ctrl + Option + Command(⌘) + Esc  또는  Ctrl + Option + Shift + Q\n"
        "전체 화면 전환: Ctrl + Option + Shift + F  ·  권장 인터넷 속도 · 내려받기 25 Mbps, 올리기 2 Mbps",
        "Return to settings from the remote screen: Ctrl + Option + Command + Esc  or  Ctrl + Option + Shift + Q\n"
        "Toggle fullscreen: Ctrl + Option + Shift + F  ·  Recommended speed · 25 Mbps down, 2 Mbps up"
    )), FALSE, FALSE, 0);

    gtk_widget_show_all(g_window);
    gtk_widget_hide(g_code_box);

    if (auto_connect) {
        g_idle_add(idle_auto_connect, NULL);
    }

    gtk_main();
}
