#ifndef FINAL_FUSION_UI_GTK_H
#define FINAL_FUSION_UI_GTK_H

typedef struct {
    int resolution;
    int screen_border;     /* 0=fill, 1=small border */
    int keyboard_idx;      /* 0=auto, 1=mac, 2=pc */
    int plays_audio;
    int shares_clipboard;
    int grab_shortcuts;
    int trackpad_gestures;
    int diagnostics;
    int remote_tuning;
    int fullscreen;
    int auto_reconnect;
} FFUISettings;

/* Launch the Final Fusion native GTK3 control window (blocks until window is closed). */
void ff_gtk_run(int korean, const char *version, const char *icon_path, const char *detected_kb,
                const FFUISettings *initial, int auto_connect);

/* Thread-safe UI update functions callable from Go goroutines */
void ff_gtk_set_status(const char *status, const char *tone);
void ff_gtk_set_pairing_code(const char *code);
void ff_gtk_set_connected_state(int active);
void ff_gtk_set_resolution(int resolution);

/* Callbacks exported by Go */
extern void goOnConnectClicked(FFUISettings s);
extern void goOnDisconnectClicked(void);
extern void goOnCheckUpdateClicked(void);
extern void goOnSettingsChanged(FFUISettings s);
extern void goOnCopyHelpClicked(void);
extern void goOnWindowClosed(void);

#endif
