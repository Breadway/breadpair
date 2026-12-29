//! Serializes control messages for scrcpy-server and maps SDL keys to Android.

use crate::ffi;

const SDL_BUTTON_LMASK: u32 = 1 << 0;
const SDL_BUTTON_MMASK: u32 = 1 << 1;
const SDL_BUTTON_RMASK: u32 = 1 << 2;
const SDL_BUTTON_X1MASK: u32 = 1 << 3;
const SDL_BUTTON_X2MASK: u32 = 1 << 4;

pub const POINTER_MOUSE: u64 = u64::MAX;
pub const BUTTON_PRIMARY: u32 = 1 << 0;
pub const BUTTON_SECONDARY: u32 = 1 << 1;
pub const BUTTON_TERTIARY: u32 = 1 << 2;
pub const BUTTON_BACK: u32 = 1 << 3;
pub const BUTTON_FORWARD: u32 = 1 << 4;

pub const ACTION_DOWN: u8 = 0;
pub const ACTION_UP: u8 = 1;
pub const MOTION_MOVE: u8 = 2;
// Android keycodes used by the panel.
pub const KEY_HOME: u32 = 3;
pub const KEY_0: u32 = 7;
pub const KEY_DPAD_UP: u32 = 19;
pub const KEY_DPAD_DOWN: u32 = 20;
pub const KEY_DPAD_LEFT: u32 = 21;
pub const KEY_DPAD_RIGHT: u32 = 22;
pub const KEY_VOLUME_UP: u32 = 24;
pub const KEY_VOLUME_DOWN: u32 = 25;
pub const KEY_POWER: u32 = 26;
pub const KEY_A: u32 = 29;
pub const KEY_ALT_LEFT: u32 = 57;
pub const KEY_ALT_RIGHT: u32 = 58;
pub const KEY_SHIFT_LEFT: u32 = 59;
pub const KEY_SHIFT_RIGHT: u32 = 60;
pub const KEY_TAB: u32 = 61;
pub const KEY_SPACE: u32 = 62;
pub const KEY_ENTER: u32 = 66;
pub const KEY_DEL: u32 = 67;
pub const KEY_MENU: u32 = 82;
pub const KEY_PAGE_UP: u32 = 92;
pub const KEY_PAGE_DOWN: u32 = 93;
pub const KEY_ESCAPE: u32 = 111;
pub const KEY_FORWARD_DEL: u32 = 112;
pub const KEY_CTRL_LEFT: u32 = 113;
pub const KEY_CTRL_RIGHT: u32 = 114;
pub const KEY_META_LEFT: u32 = 117;
pub const KEY_META_RIGHT: u32 = 118;
pub const KEY_MOVE_HOME: u32 = 122;
pub const KEY_MOVE_END: u32 = 123;
pub const KEY_INSERT: u32 = 124;
pub const KEY_NUMPAD_ENTER: u32 = 160;
pub const KEY_APP_SWITCH: u32 = 187;

const META_SHIFT_ON: u32 = 0x01;
const META_ALT_ON: u32 = 0x02;
const META_ALT_LEFT_ON: u32 = 0x10;
const META_ALT_RIGHT_ON: u32 = 0x20;
const META_SHIFT_LEFT_ON: u32 = 0x40;
const META_SHIFT_RIGHT_ON: u32 = 0x80;
const META_CTRL_ON: u32 = 0x1000;
const META_CTRL_LEFT_ON: u32 = 0x2000;
const META_CTRL_RIGHT_ON: u32 = 0x4000;
const META_META_ON: u32 = 0x10000;
const META_META_LEFT_ON: u32 = 0x20000;
const META_META_RIGHT_ON: u32 = 0x40000;
const META_CAPS_LOCK_ON: u32 = 0x100000;
const META_NUM_LOCK_ON: u32 = 0x200000;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct VideoSize {
    pub width: u32,
    pub height: u32,
}

impl VideoSize {
    pub fn new(width: u32, height: u32) -> Self {
        Self {
            width: width.max(1),
            height: height.max(1),
        }
    }
}

fn write_u16(out: &mut Vec<u8>, v: u16) {
    out.extend_from_slice(&v.to_be_bytes());
}
fn write_u32(out: &mut Vec<u8>, v: u32) {
    out.extend_from_slice(&v.to_be_bytes());
}
fn write_u64(out: &mut Vec<u8>, v: u64) {
    out.extend_from_slice(&v.to_be_bytes());
}
fn write_position(out: &mut Vec<u8>, x: f32, y: f32, size: VideoSize) {
    write_u32(out, x.max(0.0).round() as u32);
    write_u32(out, y.max(0.0).round() as u32);
    write_u16(out, size.width.min(u16::MAX as u32) as u16);
    write_u16(out, size.height.min(u16::MAX as u32) as u16);
}

pub fn meta_state(mod_: u32) -> u32 {
    let mut meta = 0;
    if mod_ & ffi::SDL_KMOD_LSHIFT != 0 {
        meta |= META_SHIFT_LEFT_ON;
    }
    if mod_ & ffi::SDL_KMOD_RSHIFT != 0 {
        meta |= META_SHIFT_RIGHT_ON;
    }
    if mod_ & ffi::SDL_KMOD_LCTRL != 0 {
        meta |= META_CTRL_LEFT_ON;
    }
    if mod_ & ffi::SDL_KMOD_RCTRL != 0 {
        meta |= META_CTRL_RIGHT_ON;
    }
    if mod_ & ffi::SDL_KMOD_LALT != 0 {
        meta |= META_ALT_LEFT_ON;
    }
    if mod_ & ffi::SDL_KMOD_RALT != 0 {
        meta |= META_ALT_RIGHT_ON;
    }
    if mod_ & ffi::SDL_KMOD_LGUI != 0 {
        meta |= META_META_LEFT_ON;
    }
    if mod_ & ffi::SDL_KMOD_RGUI != 0 {
        meta |= META_META_RIGHT_ON;
    }
    if mod_ & ffi::SDL_KMOD_NUM != 0 {
        meta |= META_NUM_LOCK_ON;
    }
    if mod_ & ffi::SDL_KMOD_CAPS != 0 {
        meta |= META_CAPS_LOCK_ON;
    }
    if meta & (META_SHIFT_LEFT_ON | META_SHIFT_RIGHT_ON) != 0 {
        meta |= META_SHIFT_ON;
    }
    if meta & (META_CTRL_LEFT_ON | META_CTRL_RIGHT_ON) != 0 {
        meta |= META_CTRL_ON;
    }
    if meta & (META_ALT_LEFT_ON | META_ALT_RIGHT_ON) != 0 {
        meta |= META_ALT_ON;
    }
    if meta & (META_META_LEFT_ON | META_META_RIGHT_ON) != 0 {
        meta |= META_META_ON;
    }
    meta
}

/// Maps a key that must be injected as a keycode. Returns None for printable
/// keys that the text input path handles.
pub fn keycode_for(key: u32, ctrl: bool) -> Option<u32> {
    let special = match key {
        ffi::SDLK_RETURN => Some(KEY_ENTER),
        ffi::SDLK_KP_ENTER => Some(KEY_NUMPAD_ENTER),
        ffi::SDLK_ESCAPE => Some(KEY_ESCAPE),
        ffi::SDLK_BACKSPACE => Some(KEY_DEL),
        ffi::SDLK_TAB => Some(KEY_TAB),
        ffi::SDLK_PAGEUP => Some(KEY_PAGE_UP),
        ffi::SDLK_PAGEDOWN => Some(KEY_PAGE_DOWN),
        ffi::SDLK_DELETE => Some(KEY_FORWARD_DEL),
        ffi::SDLK_HOME => Some(KEY_MOVE_HOME),
        ffi::SDLK_END => Some(KEY_MOVE_END),
        ffi::SDLK_LEFT => Some(KEY_DPAD_LEFT),
        ffi::SDLK_RIGHT => Some(KEY_DPAD_RIGHT),
        ffi::SDLK_UP => Some(KEY_DPAD_UP),
        ffi::SDLK_DOWN => Some(KEY_DPAD_DOWN),
        ffi::SDLK_INSERT => Some(KEY_INSERT),
        ffi::SDLK_LCTRL => Some(KEY_CTRL_LEFT),
        ffi::SDLK_RCTRL => Some(KEY_CTRL_RIGHT),
        ffi::SDLK_LSHIFT => Some(KEY_SHIFT_LEFT),
        ffi::SDLK_RSHIFT => Some(KEY_SHIFT_RIGHT),
        ffi::SDLK_LALT => Some(KEY_ALT_LEFT),
        ffi::SDLK_RALT => Some(KEY_ALT_RIGHT),
        ffi::SDLK_LGUI => Some(KEY_META_LEFT),
        ffi::SDLK_RGUI => Some(KEY_META_RIGHT),
        _ => None,
    };
    if special.is_some() {
        return special;
    }
    // Letters and space are injected as key events in all modes, as scrcpy
    // does in its mixed text/keyboard mode. Text input handles the rest.
    if (b'a' as u32..=b'z' as u32).contains(&key) {
        return Some(KEY_A + (key - b'a' as u32));
    }
    if (b'A' as u32..=b'Z' as u32).contains(&key) {
        return Some(KEY_A + (key - b'A' as u32));
    }
    if key == ffi::SDLK_SPACE {
        return Some(KEY_SPACE);
    }
    if !ctrl {
        return None;
    }
    if (b'0' as u32..=b'9' as u32).contains(&key) {
        return Some(KEY_0 + (key - b'0' as u32));
    }
    None
}

pub fn inject_keycode(action: u8, keycode: u32, repeat: u32, meta: u32) -> Vec<u8> {
    let mut out = Vec::with_capacity(14);
    out.push(0);
    out.push(action);
    write_u32(&mut out, keycode);
    write_u32(&mut out, repeat);
    write_u32(&mut out, meta);
    out
}

pub fn inject_text(text: &str) -> Vec<u8> {
    let mut end = text.len().min(300);
    while end > 0 && !text.is_char_boundary(end) {
        end -= 1;
    }
    let bytes = &text.as_bytes()[..end];
    let mut out = Vec::with_capacity(5 + bytes.len());
    out.push(1);
    write_u32(&mut out, bytes.len() as u32);
    out.extend_from_slice(bytes);
    out
}

#[allow(clippy::too_many_arguments)] // one per field of the wire message
pub fn inject_touch(
    action: u8,
    pointer_id: u64,
    x: f32,
    y: f32,
    size: VideoSize,
    pressure: f32,
    action_button: u32,
    buttons: u32,
) -> Vec<u8> {
    let mut out = Vec::with_capacity(32);
    out.push(2);
    out.push(action);
    write_u64(&mut out, pointer_id);
    write_position(&mut out, x, y, size);
    let p = (pressure.clamp(0.0, 1.0) * 65536.0) as u32;
    write_u16(&mut out, p.min(0xffff) as u16);
    write_u32(&mut out, action_button);
    write_u32(&mut out, buttons);
    out
}

pub fn inject_scroll(
    x: f32,
    y: f32,
    size: VideoSize,
    hscroll: f32,
    vscroll: f32,
    buttons: u32,
) -> Vec<u8> {
    let mut out = Vec::with_capacity(21);
    out.push(3);
    write_position(&mut out, x, y, size);
    let fixed = |v: f32| -> i16 {
        let n = (v / 16.0).clamp(-1.0, 1.0);
        (n * 32768.0).round().clamp(-32768.0, 32767.0) as i16
    };
    write_u16(&mut out, fixed(hscroll) as u16);
    write_u16(&mut out, fixed(vscroll) as u16);
    write_u32(&mut out, buttons);
    out
}

pub fn back_or_screen_on(action: u8) -> [u8; 2] {
    [4, action]
}

pub fn get_clipboard(copy_key: u8) -> [u8; 2] {
    [8, copy_key]
}

pub fn set_clipboard(sequence: u64, paste: bool, text: &str) -> Vec<u8> {
    let mut end = text.len().min((1 << 18) - 14);
    while end > 0 && !text.is_char_boundary(end) {
        end -= 1;
    }
    let bytes = &text.as_bytes()[..end];
    let mut out = Vec::with_capacity(10 + bytes.len());
    out.push(9);
    write_u64(&mut out, sequence);
    out.push(if paste { 1 } else { 0 });
    write_u32(&mut out, bytes.len() as u32);
    out.extend_from_slice(bytes);
    out
}

pub fn set_display_power(on: bool) -> [u8; 2] {
    [10, if on { 1 } else { 0 }]
}

pub fn rotate_device() -> [u8; 1] {
    [11]
}

pub fn expand_notification_panel() -> [u8; 1] {
    [5]
}
pub fn collapse_panels() -> [u8; 1] {
    [7]
}
pub fn reset_video() -> [u8; 1] {
    [17]
}

pub fn map_buttons(state: u32) -> u32 {
    let mut out = 0;
    if state & SDL_BUTTON_LMASK != 0 {
        out |= BUTTON_PRIMARY;
    }
    if state & SDL_BUTTON_RMASK != 0 {
        out |= BUTTON_SECONDARY;
    }
    if state & SDL_BUTTON_MMASK != 0 {
        out |= BUTTON_TERTIARY;
    }
    if state & SDL_BUTTON_X1MASK != 0 {
        out |= BUTTON_BACK;
    }
    if state & SDL_BUTTON_X2MASK != 0 {
        out |= BUTTON_FORWARD;
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn serializes_touch_event() {
        let msg = inject_touch(
            ACTION_DOWN,
            POINTER_MOUSE,
            12.0,
            34.0,
            VideoSize::new(1080, 2392),
            1.0,
            BUTTON_PRIMARY,
            BUTTON_PRIMARY,
        );
        assert_eq!(msg.len(), 32);
        assert_eq!(msg[0], 2);
        assert_eq!(msg[1], 0);
        assert_eq!(&msg[2..10], &u64::MAX.to_be_bytes());
        assert_eq!(&msg[10..14], &12u32.to_be_bytes());
        assert_eq!(&msg[14..18], &34u32.to_be_bytes());
        assert_eq!(&msg[18..20], &1080u16.to_be_bytes());
        assert_eq!(&msg[20..22], &2392u16.to_be_bytes());
        assert_eq!(&msg[22..24], &0xffffu16.to_be_bytes());
        assert_eq!(&msg[24..28], &BUTTON_PRIMARY.to_be_bytes());
        assert_eq!(&msg[28..32], &BUTTON_PRIMARY.to_be_bytes());
    }

    #[test]
    fn serializes_text_and_clipboard() {
        let t = inject_text("hi");
        assert_eq!(&t[..5], &[1, 0, 0, 0, 2]);
        assert_eq!(&t[5..], b"hi");
        let c = set_clipboard(7, true, "x");
        assert_eq!(c[0], 9);
        assert_eq!(&c[1..9], &7u64.to_be_bytes());
        assert_eq!(c[9], 1);
        assert_eq!(&c[10..14], &1u32.to_be_bytes());
    }

    #[test]
    fn serializes_keycode_and_meta() {
        let m = inject_keycode(ACTION_DOWN, KEY_A, 0, meta_state(ffi::SDL_KMOD_LSHIFT));
        assert_eq!(m.len(), 14);
        assert_eq!(m[0], 0);
        assert_eq!(m[1], 0);
        assert_eq!(&m[2..6], &KEY_A.to_be_bytes());
        assert_eq!(&m[10..14], &0x41u32.to_be_bytes());
        assert_eq!(keycode_for(b'a' as u32, false), Some(KEY_A));
        assert_eq!(keycode_for(ffi::SDLK_SPACE, false), Some(KEY_SPACE));
        assert_eq!(keycode_for(ffi::SDLK_RETURN, false), Some(KEY_ENTER));
    }

    #[test]
    fn serializes_scroll_and_power() {
        let s = inject_scroll(10.0, 20.0, VideoSize::new(100, 200), 16.0, -16.0, 0);
        assert_eq!(s.len(), 21);
        assert_eq!(s[0], 3);
        assert_eq!(&s[13..15], &0x7fffu16.to_be_bytes());
        assert_eq!(&s[15..17], &0x8000u16.to_be_bytes());
        assert_eq!(set_display_power(false), [10, 0]);
    }
}
