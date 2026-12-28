#ifndef SC_PANEL_H
#define SC_PANEL_H
#include <stdbool.h>
#include <stdint.h>
bool bp_panel_start(const char *title, const char *fifo_path);
int bp_panel_pump(void);
// Reads the fifo and animates the view. True when it has just given way to video.
bool bp_panel_tick(void); // 1 serial ready, -1 quit, 0 waiting
const char *bp_panel_serial(void);
void *bp_panel_window(void);
void *bp_panel_renderer(void);
bool bp_panel_active(void);
void bp_panel_draw(void *renderer);
void bp_panel_first_frame(void);
#endif
