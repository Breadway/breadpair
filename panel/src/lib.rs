//! The Slint loading view for breadpair, drawn into scrcpy's own window.
//! C calls the exported functions; pixels are premultiplied RGBA.

use std::{
    cell::RefCell,
    ffi::CStr,
    os::raw::{c_char, c_int},
    rc::Rc,
    time::{Duration, Instant},
};

use slint::{
    PlatformError,
    platform::{
        Platform, WindowAdapter,
        software_renderer::{MinimalSoftwareWindow, PremultipliedRgbaColor, RepaintBufferType, SoftwareRenderer},
    },
};

slint::include_modules!();

thread_local! {
    static MADE: RefCell<Option<Rc<MinimalSoftwareWindow>>> = const { RefCell::new(None) };
    static VIEW: RefCell<Option<View>> = const { RefCell::new(None) };
}

struct Shared;

impl Platform for Shared {
    fn create_window_adapter(&self) -> Result<Rc<dyn WindowAdapter>, PlatformError> {
        let window = MinimalSoftwareWindow::new(RepaintBufferType::NewBuffer);
        MADE.set(Some(window.clone()));
        Ok(window)
    }
    fn cursor_flash_cycle(&self) -> Duration {
        Duration::ZERO
    }
}

struct View {
    ui: Loading,
    window: Rc<MinimalSoftwareWindow>,
    buffer: Vec<u8>,
    started: Instant,
}

#[unsafe(no_mangle)]
pub extern "C" fn bp_panel_new() -> c_int {
    let first = VIEW.with(|v| v.borrow().is_none());
    if first {
        if slint::platform::set_platform(Box::new(Shared)).is_err() {
            return 0;
        }
    }
    let made = Loading::new();
    let Ok(ui) = made else { return 0 };
    let Some(window) = MADE.with(|m| m.borrow_mut().take()) else {
        return 0;
    };
    VIEW.with(|v| {
        *v.borrow_mut() = Some(View {
            ui,
            window,
            buffer: Vec::new(),
            started: Instant::now(),
        })
    });
    1
}

#[unsafe(no_mangle)]
pub extern "C" fn bp_panel_free() {
    VIEW.with(|v| v.borrow_mut().take());
}

#[unsafe(no_mangle)]
pub unsafe extern "C" fn bp_panel_set_status(text: *const c_char) {
    if text.is_null() {
        return;
    }
    let Ok(text) = unsafe { CStr::from_ptr(text) }.to_str() else {
        return;
    };
    let text: slint::SharedString = text.into();
    VIEW.with(|v| {
        if let Some(view) = v.borrow().as_ref() {
            view.ui.set_status(text);
        }
    });
}

/// Renders the loading view at width x height into RGBA bytes. Returns 1 if
/// drawn. The caller supplies a buffer of width * height * 4 bytes.
#[unsafe(no_mangle)]
pub unsafe extern "C" fn bp_panel_render(width: u32, height: u32, out: *mut u8) -> c_int {
    if width == 0 || height == 0 || out.is_null() {
        return 0;
    }
    VIEW.with(|v| {
        let mut slot = v.borrow_mut();
        let Some(view) = slot.as_mut() else {
            return 0;
        };
        let t = view.started.elapsed().as_secs_f32();
        // Pulsing bar with an eased back and forth, plus a slow breath.
        let cycle = (t * 0.42).fract();
        let phase = if cycle < 0.5 { cycle * 2.0 } else { (1.0 - cycle) * 2.0 };
        let phase = phase * phase * (3.0 - 2.0 * phase);
        let fade = 0.65 + 0.35 * (t * 2.2).sin().abs();
        view.ui.set_phase(phase);
        view.ui.set_fade(fade);
        view.window.set_size(slint::PhysicalSize::new(width, height));
        view.window.request_redraw();
        let mut rendered = false;
        view.window.draw_if_needed(|renderer| {
            draw(renderer, &mut view.buffer, width, height);
            rendered = true;
        });
        if !rendered {
            // A redraw was not needed, but the caller still needs pixels.
            let mut any = false;
            view.window.draw_if_needed(|renderer| {
                draw(renderer, &mut view.buffer, width, height);
                any = true;
            });
            if !any && view.buffer.len() != (width * height * 4) as usize {
                return 0;
            }
        }
        let len = (width * height * 4) as usize;
        if view.buffer.len() < len {
            return 0;
        }
        unsafe { std::ptr::copy_nonoverlapping(view.buffer.as_ptr(), out, len) };
        1
    })
}

fn draw(renderer: &SoftwareRenderer, buffer: &mut Vec<u8>, width: u32, height: u32) {
    let len = (width * height * 4) as usize;
    buffer.resize(len, 0);
    buffer.fill(0);
    let (_, pixels, _) = unsafe { buffer.align_to_mut::<PremultipliedRgbaColor>() };
    // align_to_mut may give a shorter slice if len is not a multiple; it is 4-aligned.
    renderer.render(&mut pixels[..(width * height) as usize], width as usize);
}
