#include "panel.h"
#include <SDL3/SDL.h>
#include <dlfcn.h>
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

static SDL_Window *win;
static SDL_Renderer *ren;
static SDL_Texture *tex;
static void *lib;
static int fd = -1;
static char serial[128];
static char linebuf[1024];
static int linelen;
static bool got_serial;
static bool quit;
static bool show;
static bool frame;
static uint8_t *pixels;
static uint32_t tw, th;
typedef int (*new_fn)(void);
typedef void (*set_fn)(const char *);
typedef int (*render_fn)(uint32_t, uint32_t, uint8_t *);
static new_fn p_new;
static set_fn p_command;
static render_fn p_render;

static void open_lib(void) {
    if (lib || p_new) return;
    const char *path = getenv("BREADPAIR_PANEL_LIB");
    char fallback[512];
    if (!path || !*path) {
        const char *home = getenv("HOME");
        snprintf(fallback, sizeof fallback, "%s/.local/lib/breadpair/libbreadpair_panel.so", home ? home : ".");
        path = fallback;
    }
    lib = dlopen(path, RTLD_NOW);
    if (!lib) { fprintf(stderr, "breadpair panel: %s\n", dlerror()); return; }
    p_new = (new_fn)dlsym(lib, "bp_panel_new");
    p_command = (set_fn)dlsym(lib, "bp_panel_command");
    p_render = (render_fn)dlsym(lib, "bp_panel_render");
}

static void consume(const char *line) {
    if (strncmp(line, "serial ", 7) == 0) {
        snprintf(serial, sizeof serial, "%.127s", line + 7);
        got_serial = true;
    } else if (strncmp(line, "show", 4) == 0) {
        show = true;
    } else if (p_command) {
        p_command(line);
    }
}

bool bp_panel_start(const char *title, const char *fifo_path) {
    if (!SDL_InitSubSystem(SDL_INIT_VIDEO)) {
        fprintf(stderr, "breadpair panel: SDL video: %s\n", SDL_GetError());
        return false;
    }
#ifdef SDL_HINT_APP_ID
    SDL_SetHint(SDL_HINT_APP_ID, "breadpair-phone");
#endif
    win = SDL_CreateWindow(title ? title : "Phone", 540, 1100,
                           SDL_WINDOW_HIGH_PIXEL_DENSITY | SDL_WINDOW_RESIZABLE);
    if (!win) { fprintf(stderr, "breadpair panel: window: %s\n", SDL_GetError()); return false; }
    ren = SDL_CreateRenderer(win, NULL);
    if (!ren) { fprintf(stderr, "breadpair panel: renderer: %s\n", SDL_GetError()); return false; }
    fd = open(fifo_path, O_RDWR | O_NONBLOCK);
    if (fd < 0) { fprintf(stderr, "breadpair panel: fifo %s\n", fifo_path); return false; }
    open_lib();
    if (!p_new || !p_new()) { fprintf(stderr, "breadpair panel: Slint not loaded\n"); return false; }
    SDL_ShowWindow(win);
    return true;
}

bool bp_panel_tick(void) {
    bool was_active = bp_panel_active();
    if (fd >= 0) {
        char buf[512];
        ssize_t n;
        while ((n = read(fd, buf, sizeof buf)) > 0) {
            for (ssize_t i = 0; i < n; i++) {
                if (buf[i] == '\n') {
                    linebuf[linelen] = 0;
                    consume(linebuf);
                    linelen = 0;
                } else if (linelen < (int)sizeof(linebuf) - 1) {
                    linebuf[linelen++] = buf[i];
                }
            }
        }
    }
    if (was_active && !bp_panel_active()) return true;
    if (!was_active) return false;
    static uint64_t drawn;
    if (SDL_GetTicks() - drawn < 30) return false;
    drawn = SDL_GetTicks();
    if (p_render) {
        int w = 0, h = 0;
        SDL_GetWindowSizeInPixels(win, &w, &h);
        if (w > 0 && h > 0) {
            if (!tex || tw != (uint32_t)w || th != (uint32_t)h) {
                if (tex) SDL_DestroyTexture(tex);
                free(pixels);
                tw = w; th = h;
                pixels = malloc((size_t)w * h * 4);
                tex = SDL_CreateTexture(ren, SDL_PIXELFORMAT_RGBA32, SDL_TEXTUREACCESS_STREAMING, w, h);
            }
            if (pixels && tex && p_render(tw, th, pixels)) {
                SDL_UpdateTexture(tex, NULL, pixels, w * 4);
                SDL_SetRenderDrawColor(ren, 11, 17, 20, 255);
                SDL_RenderClear(ren);
                SDL_RenderTexture(ren, tex, NULL, NULL);
                SDL_RenderPresent(ren);
            }
        }
    }
    return false;
}

int bp_panel_pump(void) {
    SDL_Event ev;
    while (SDL_PollEvent(&ev)) {
        if (ev.type == SDL_EVENT_QUIT) quit = true;
    }
    if (quit) return -1;
    bp_panel_tick();
    return got_serial ? 1 : 0;
}

const char *bp_panel_serial(void) { return got_serial ? serial : NULL; }
void *bp_panel_window(void) { return win; }
void *bp_panel_renderer(void) { return ren; }
bool bp_panel_active(void) { return win && !(show && frame); }
void bp_panel_draw(void *renderer) {
    SDL_Renderer *r = renderer;
    if (!r || !tex) return;
    SDL_SetRenderDrawColor(r, 11, 17, 20, 255);
    SDL_RenderClear(r);
    SDL_RenderTexture(r, tex, NULL, NULL);
}
void bp_panel_first_frame(void) { frame = true; }
