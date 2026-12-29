//! Mouse, wheel and keyboard input from SDL events to scrcpy control messages.

use std::ffi::CStr;

use crate::{
    client::Shared,
    control::{self, VideoSize},
    ffi,
};

pub struct Input {
    buttons: u32,
    video_size: Option<VideoSize>,
    pixel: (u32, u32),
    logical: (i32, i32),
}

impl Input {
    pub fn new() -> Self {
        Self {
            buttons: 0,
            video_size: None,
            pixel: (1, 1),
            logical: (1, 1),
        }
    }

    pub fn set_layout(&mut self, pixel: (u32, u32), logical: (i32, i32), video: Option<VideoSize>) {
        self.pixel = (pixel.0.max(1), pixel.1.max(1));
        self.logical = (logical.0.max(1), logical.1.max(1));
        self.video_size = video;
    }

    /// Maps logical window coordinates (what SDL events use) to phone video
    /// coordinates. Returns None outside the video rectangle unless clamp is set.
    fn map(&self, x: f32, y: f32, clamp: bool) -> Option<(f32, f32, VideoSize)> {
        let size = self.video_size?;
        let px = x * self.pixel.0 as f32 / self.logical.0 as f32;
        let py = y * self.pixel.1 as f32 / self.logical.1 as f32;
        let (ox, oy, dw, dh) = video_rect(self.pixel, size);
        if !clamp && (px < ox || py < oy || px >= ox + dw || py >= oy + dh) {
            return None;
        }
        let vx = ((px - ox) * size.width as f32 / dw).clamp(0.0, (size.width - 1) as f32);
        let vy = ((py - oy) * size.height as f32 / dh).clamp(0.0, (size.height - 1) as f32);
        Some((vx, vy, size))
    }

    /// Records a button press or release. A press outside the video is
    /// ignored; a release of a forwarded press is always reported, clamped to
    /// the video, so the phone never keeps a finger down.
    fn press(&mut self, button: u32, down: bool, x: f32, y: f32) -> Option<(f32, f32, VideoSize)> {
        let bit = 1 << (button - 1);
        if !down && self.buttons & bit == 0 {
            return None;
        }
        let at = self.map(x, y, !down)?;
        if down {
            self.buttons |= bit;
        } else {
            self.buttons &= !bit;
        }
        Some(at)
    }

    fn touch_button(&mut self, button: u32, down: bool, x: f32, y: f32, shared: &Shared) {
        let Some((x, y, size)) = self.press(button, down, x, y) else {
            return;
        };
        let action_button = control::map_buttons(1 << (button - 1));
        shared.send_control(&control::inject_touch(
            if down {
                control::ACTION_DOWN
            } else {
                control::ACTION_UP
            },
            control::POINTER_MOUSE,
            x,
            y,
            size,
            if down { 1.0 } else { 0.0 },
            action_button,
            control::map_buttons(self.buttons),
        ));
    }

    /// Handles one SDL event while the video is visible. Returns true to quit.
    pub fn handle_event(&mut self, event: &ffi::SDL_Event, shared: &Shared) -> bool {
        unsafe {
            let kind = event.type_;
            match kind {
                ffi::SDL_EventType_SDL_EVENT_MOUSE_MOTION => {
                    let e = event.motion;
                    if self.buttons & control::BUTTON_PRIMARY != 0
                        && let Some((x, y, size)) = self.map(e.x, e.y, true)
                    {
                        let buttons = control::map_buttons(self.buttons);
                        shared.send_control(&control::inject_touch(
                            control::MOTION_MOVE,
                            control::POINTER_MOUSE,
                            x,
                            y,
                            size,
                            1.0,
                            0,
                            buttons,
                        ));
                    }
                }
                ffi::SDL_EventType_SDL_EVENT_MOUSE_BUTTON_DOWN
                | ffi::SDL_EventType_SDL_EVENT_MOUSE_BUTTON_UP => {
                    let e = event.button;
                    let button = e.button as u32;
                    let down = e.down;
                    if !(ffi::SDL_BUTTON_LEFT..=ffi::SDL_BUTTON_X2).contains(&button) {
                        return false;
                    }
                    let held = self.buttons & (1 << (button - 1)) != 0;
                    let shift = ffi::SDL_GetModState() as u32 & ffi::SDL_KMOD_SHIFT != 0;
                    // Shift forwards secondary clicks to the phone; otherwise they are shortcuts.
                    if button == ffi::SDL_BUTTON_LEFT || shift || (!down && held) {
                        self.touch_button(button, down, e.x, e.y, shared);
                        return false;
                    }
                    let action = if down {
                        control::ACTION_DOWN
                    } else {
                        control::ACTION_UP
                    };
                    match button {
                        ffi::SDL_BUTTON_RIGHT => {
                            shared.send_control(&control::back_or_screen_on(action))
                        }
                        ffi::SDL_BUTTON_MIDDLE => {
                            shared.send_control(&control::inject_keycode(
                                action,
                                control::KEY_HOME,
                                0,
                                0,
                            ));
                        }
                        ffi::SDL_BUTTON_X1 => {
                            shared.send_control(&control::inject_keycode(
                                action,
                                control::KEY_APP_SWITCH,
                                0,
                                0,
                            ));
                        }
                        _ => {
                            if down {
                                shared.send_control(&control::expand_notification_panel());
                            }
                        }
                    }
                }
                ffi::SDL_EventType_SDL_EVENT_MOUSE_WHEEL => {
                    let e = event.wheel;
                    if let Some((x, y, size)) = self.map(e.mouse_x, e.mouse_y, true) {
                        let buttons = control::map_buttons(self.buttons);
                        shared.send_control(&control::inject_scroll(x, y, size, e.x, e.y, buttons));
                    }
                }
                ffi::SDL_EventType_SDL_EVENT_KEY_DOWN | ffi::SDL_EventType_SDL_EVENT_KEY_UP => {
                    let e = event.key;
                    return self.key_event(&e, shared);
                }
                ffi::SDL_EventType_SDL_EVENT_TEXT_INPUT => {
                    let mods = ffi::SDL_GetModState() as u32;
                    if mods & (ffi::SDL_KMOD_LALT | ffi::SDL_KMOD_LGUI) != 0 {
                        return false;
                    }
                    let e = event.text;
                    if !e.text.is_null()
                        && let Ok(text) = CStr::from_ptr(e.text).to_str()
                    {
                        // Letters and space are sent as key events.
                        let handled_by_key = text.len() == 1
                            && (text.as_bytes()[0].is_ascii_alphabetic() || text == " ");
                        if !text.is_empty() && !handled_by_key {
                            shared.send_control(&control::inject_text(text));
                        }
                    }
                }
                _ => {}
            }
        }
        false
    }

    fn key_event(&mut self, e: &ffi::SDL_KeyboardEvent, shared: &Shared) -> bool {
        let key = e.key;
        let down = e.down;
        let repeat = e.repeat;
        let mut mods = e.mod_ as u32;
        if mods & ffi::SDL_KMOD_MODE != 0 {
            mods |= ffi::SDL_KMOD_RALT;
        }
        let shortcut_mask = ffi::SDL_KMOD_LALT | ffi::SDL_KMOD_LGUI;
        let is_shortcut =
            mods & shortcut_mask != 0 || matches!(key, ffi::SDLK_LALT | ffi::SDLK_LGUI);
        if is_shortcut {
            let shift = mods & ffi::SDL_KMOD_SHIFT != 0;
            let action = if down {
                control::ACTION_DOWN
            } else {
                control::ACTION_UP
            };
            match key {
                ffi::SDLK_Q => {
                    if down {
                        return true;
                    }
                }
                ffi::SDLK_B | ffi::SDLK_BACKSPACE => {
                    if !shift && !repeat {
                        shared.send_control(&control::back_or_screen_on(action));
                    }
                }
                ffi::SDLK_H => {
                    if !shift && !repeat {
                        shared.send_control(&control::inject_keycode(
                            action,
                            control::KEY_HOME,
                            0,
                            0,
                        ));
                    }
                }
                ffi::SDLK_S => {
                    if !shift && !repeat {
                        shared.send_control(&control::inject_keycode(
                            action,
                            control::KEY_APP_SWITCH,
                            0,
                            0,
                        ));
                    }
                }
                ffi::SDLK_M => {
                    if !shift && !repeat {
                        shared.send_control(&control::inject_keycode(
                            action,
                            control::KEY_MENU,
                            0,
                            0,
                        ));
                    }
                }
                ffi::SDLK_P => {
                    if !shift && !repeat {
                        shared.send_control(&control::inject_keycode(
                            action,
                            control::KEY_POWER,
                            0,
                            0,
                        ));
                    }
                }
                ffi::SDLK_O => {
                    if down && !repeat {
                        shared.send_control(&control::set_display_power(shift));
                    }
                }
                ffi::SDLK_UP | ffi::SDLK_DOWN => {
                    if !shift {
                        let keycode = if key == ffi::SDLK_UP {
                            control::KEY_VOLUME_UP
                        } else {
                            control::KEY_VOLUME_DOWN
                        };
                        shared.send_control(&control::inject_keycode(action, keycode, 0, 0));
                    }
                }
                ffi::SDLK_C | ffi::SDLK_X => {
                    if down && !shift && !repeat {
                        let copy = if key == ffi::SDLK_C { 1 } else { 2 };
                        shared.send_control(&control::get_clipboard(copy));
                    }
                }
                ffi::SDLK_V => {
                    if down
                        && !repeat
                        && let Some(text) = host_clipboard()
                    {
                        if shift {
                            shared.send_control(&control::inject_text(&text));
                        } else {
                            shared.send_control(&control::set_clipboard(0, true, &text));
                        }
                    }
                }
                ffi::SDLK_N => {
                    if down && !repeat {
                        if shift {
                            shared.send_control(&control::collapse_panels());
                        } else {
                            shared.send_control(&control::expand_notification_panel());
                        }
                    }
                }
                ffi::SDLK_R if down && !repeat => {
                    if shift {
                        shared.send_control(&control::reset_video());
                    } else {
                        shared.send_control(&control::rotate_device());
                    }
                }
                _ => {}
            }
            return false;
        }
        let ctrl = mods & ffi::SDL_KMOD_CTRL != 0;
        // As scrcpy does: give the phone the desktop clipboard before it pastes.
        if ctrl
            && down
            && !repeat
            && key == ffi::SDLK_V
            && mods & ffi::SDL_KMOD_SHIFT == 0
            && let Some(text) = host_clipboard()
        {
            shared.send_control(&control::set_clipboard(0, false, &text));
        }
        if let Some(keycode) = control::keycode_for(key, ctrl) {
            let action = if down {
                control::ACTION_DOWN
            } else {
                control::ACTION_UP
            };
            let repeat = if down && repeat { 1 } else { 0 };
            shared.send_control(&control::inject_keycode(
                action,
                keycode,
                repeat,
                control::meta_state(mods),
            ));
        }
        false
    }
}

pub fn video_rect(pixel: (u32, u32), size: VideoSize) -> (f32, f32, f32, f32) {
    let (pw, ph) = (pixel.0 as f32, pixel.1 as f32);
    let vw = size.width as f32;
    let vh = size.height as f32;
    let scale = (pw / vw).min(ph / vh);
    let dw = vw * scale;
    let dh = vh * scale;
    ((pw - dw) / 2.0, (ph - dh) / 2.0, dw, dh)
}

fn host_clipboard() -> Option<String> {
    unsafe {
        let raw = ffi::SDL_GetClipboardText();
        if raw.is_null() {
            return None;
        }
        let text = CStr::from_ptr(raw).to_string_lossy().into_owned();
        ffi::SDL_free(raw as *mut std::ffi::c_void);
        // SDL returns "" for an empty or non-text clipboard.
        (!text.is_empty()).then_some(text)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn keeps_aspect_ratio() {
        let (x, y, w, h) = video_rect((1080, 2392), VideoSize::new(1080, 2392));
        assert_eq!((x, y, w, h), (0.0, 0.0, 1080.0, 2392.0));
        let (x, y, w, h) = video_rect((1080, 1200), VideoSize::new(1080, 2392));
        assert!((h - 1200.0).abs() < 0.01);
        assert!(w < 1080.0);
        assert!(x > 0.0);
        assert!(y.abs() < 0.01);
    }

    #[test]
    fn releases_outside_the_video_are_reported() {
        let mut input = Input::new();
        input.set_layout((200, 100), (200, 100), Some(VideoSize::new(100, 100)));
        assert!(input.press(1, true, 10.0, 50.0).is_none());
        assert!(input.press(1, false, 10.0, 50.0).is_none());
        assert!(input.press(1, true, 100.0, 50.0).is_some());
        let (x, _, _) = input.press(1, false, 199.0, 50.0).unwrap();
        assert_eq!(x, 99.0);
        assert_eq!(input.buttons, 0);
    }
}
