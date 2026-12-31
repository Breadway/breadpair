# breadpair

Phone control and notifications for BOS. The phone stays on its own Wi-Fi or
mobile data, and the laptop talks to it over Bluetooth and a private Wi-Fi
Direct link. No shared network is needed.

```
Super+X              open or close the phone
phone doctor         check what is missing or broken
phone setup          install, pair and prepare
```

## What it does

- **Phone panel**: a full-height strip on the right, on every workspace. It
  opens immediately with a Slint progress screen in the pywal colors, then the
  same window shows the live screen, with audio, once the phone is unlocked. Press the
  key again, or close the window, to cancel while it is connecting. Other windows move over for
  it and back when it closes. Closing the panel locks the phone if `phone up`
  unlocked it.
- **Phone app**: status, a health check, recent notifications (reply, open,
  dismiss), which apps pop up, pairing and the unlock PIN.
- **Notifications**: phone notifications become `bread.phone.notification`
  events. The apps you switch on in the Phone app pop up on the desktop. Tapping a
  popup opens that notification's app on the phone and raises the phone panel.
  Action buttons and reply fields appear where the phone app exposes them.
  After a Bluetooth drop the phone sends what it is showing, so missed
  notifications arrive and dismissed ones go away.
- **Unlock**: with a saved PIN, opening unlocks the phone, and closing locks it.
- **Bread events and commands**: `bread.phone.*` events and
  `bread.command.phone.*` commands, plus a breadbar widget.

## How it connects

1. `phone daemon` (a user service) advertises the link over Bluetooth LE at a
   100 ms interval. The phone's companion waits for the paired laptop, which
   works while the phone's screen is off.
2. `phone up` starts a Wi-Fi Direct group and asks the phone to join it. The
   group uses the current Wi-Fi network's channel if it can, then 5180 MHz,
   5745 MHz and 2.4 GHz in that order, so a laptop on 5 GHz Wi-Fi gets a 5 GHz
   link. The phone gets a DHCP lease from the laptop.
3. `adb` connects over that link, the phone is unlocked if a PIN is saved, and
   the panel shows the screen.

The phone keeps its normal internet. The laptop's own Wi-Fi is taken over for
the session and handed back on `phone down`, rejoining the same network it was
on. When the laptop is only online through Wi-Fi, expect a short dropout on
opening and closing.

## Installation

```
bakery install breadpair
phone setup
```

Until the first stable release it is only on the beta track
(`bakery track set beta`, which applies to every bakery package). After a
`bakery update`, `phone doctor` says if the root helper needs reinstalling.

This installs `phone`, `breadpair-panel`, the Phone app (`breadpair-app`) and
the user service. `phone setup`
then prints the two `sudo` commands for the root helper. The Android companion
app is not part of the bakery package yet: build it from a checkout (see "Phone
setup" below).

### From source

Packages on BOS/Arch: `wpa_supplicant`, `dnsmasq`, `bluez`, `bluez-utils`,
`iw`, `android-tools`, `scrcpy` (for `scrcpy-server`), `sdl3`, `ffmpeg`,
`libsecret`, `libnotify`, `zenity`, `ufw`, `go`.

To build the panel and the companion app you also need `cargo`, `clang`
(libclang for the FFI bindings), a JDK, `zip`, and an Android SDK with
platform 35 and build-tools 35.0.0 under `~/Android` (override with `SDK=` and
`BUILD_TOOLS=`).

```
go build -o phone ./cmd/phone
phone setup
```

From source, `phone setup` installs `~/.local/bin/phone` and the user service
(with the bakery package it leaves both alone).
The Wi-Fi work needs root, so it also uses a root-owned helper at
`/usr/local/libexec/breadpair-helper`. The helper is a copy of the same binary
under that name; it accepts only its fixed actions and checks every argument.
Sudoers allows only that helper path and nothing else. On first run `phone
setup` stages both files and prints the two `sudo install` commands:

```
sudo install -Dm755 ~/.config/breadpair/breadpair-helper /usr/local/libexec/breadpair-helper
sudo install -m 440 ~/.config/breadpair/sudoers.d-breadpair /etc/sudoers.d/breadpair
sudo visudo -cf /etc/sudoers.d/breadpair
```

Run `phone setup` again after that. `dist/sudoers.d-breadpair` is the same rule
for package installs.

The panel is a Rust scrcpy client: SDL3 for the window, FFmpeg for video and
Opus audio decoding (on the GPU through VAAPI where it works, in software otherwise;
`BREADPAIR_HWDEC=0` forces software), and the Slint loading view in the same window. It still
uses the `scrcpy-server` jar from the installed `scrcpy` package, which it
pushes to the phone over adb. Build it once:

```
cargo fetch --locked --manifest-path panel/Cargo.toml
panel/build.sh
```

This installs `~/.local/bin/breadpair-panel`. `app/build.sh` does the same for
the Phone app. It is written in Slint and takes its colours from knead. When `DISPLAY` is set the panel
uses X11 through knead's Xwayland: SDL3's Wayland backend currently hangs and
crashes knead's compositor. It does video, audio, mouse,
keyboard, clipboard and the scrcpy shortcuts, but not recording, OTG, UHID or
camera mirroring. Its log is `~/.local/state/breadpair/panel.log`.

Phone setup, once:
1. `make -C android && adb install -r android/breadpair-companion.apk`.
2. Enable Developer options and USB debugging, plug in, allow this computer.
3. `phone pair` shares the key, grants the companion's permissions and turns
   on its notification listener. `phone setup` does this for you when the phone
   is on USB.
4. Optional: `phone pin` saves the unlock PIN in the keyring (`phone pin
   forget` removes it). It is removed if it fails twice in a row.

The companion starts again by itself after a phone restart or an app update.
After a phone restart, plug it in and run `phone prepare` once. That makes
`adb` listen on port 5555 until the next restart. Unknown computers still need
approval on the phone.

### Key and window placement

`phone setup` does not add the key or place the window. Bind a key to
`phone toggle` in Hyprland or knead. For the side panel, add this to
`~/.config/knead/rules.json`:

```
{"app": "breadpair-phone", "side": "right", "size": [1080, 2392]}
```

The size is the phone's screen resolution.

### Bread modules

Copy `examples/phone-widget.lua` into `~/.config/bread/modules/` and run
`bread reload` to add the breadbar widget. All events and
commands are listed in [EVENTS.md](EVENTS.md).

## Commands

```
phone up             open the panel
phone down           close the panel, lock the phone, hand Wi-Fi back
phone toggle         up or down (used by Super+X)
phone status         state of the link and panel
phone daemon         Bluetooth link, bread events, notifications (user service)
phone doctor         check tools, service, pairing, phone
phone setup          install the service, pair and prepare
phone pair           share the link key over USB, once
phone pin [forget]   save or remove the unlock PIN
phone prepare        over USB, after each phone restart
```

## Limitations

- Wi-Fi Direct shares the laptop's Wi-Fi card with your normal Wi-Fi. On one
  channel only (2.4 GHz, or 5 GHz on a channel that allows a group owner), the
  link works but is slower than on ethernet.
- On a DFS 5 GHz channel (as `NCC` was), the laptop can join the Wi-Fi but
  cannot start a group there; it falls back to another channel.
- After the laptop service restarts, notifications already on the phone are
  remembered but not announced again.
- Ongoing notifications, which normally include incoming calls, and silent ones
  are not sent to the laptop.
- Wireless debugging does not start by itself after a phone restart.
- Notification replies need `zenity` on the laptop. Sensitive notifications such
  as some one-time codes may be hidden by Android until the phone is unlocked.
- The phone app can be frozen by aggressive battery saving. Keep its battery
  use unrestricted.

## Layout

```
cmd/phone                 the binary
internal/daemon           Bluetooth link, bread events and commands, desktop show
internal/notify           org.freedesktop.Notifications mapping
internal/session          up/down, the panel, Wi-Fi restore
internal/wifi             wpa_supplicant, Wi-Fi Direct group, firewall
internal/helper           root helper actions and argument checks
internal/ble              BlueZ GATT peripheral and advertisement
internal/link             encrypted messages (AES-GCM, shared with Link.java)
internal/unlock           PIN unlock through the lock screen
internal/pairing          USB pairing and adb prepare
internal/setup            phone setup and doctor
internal/panel            launches the Rust panel and talks to it over a fifo
internal/state            session file and lock
internal/bread            events to and commands from breadd
internal/dhcp4, nm        DHCP client and NetworkManager queries
internal/executil         running commands, with and without sudo
app/                      the Phone app (Slint)
panel/                    Rust scrcpy client, FFmpeg/SDL3 bindings and Slint loader
android                   companion app, built with aapt2 and d8
examples/                 bread Lua modules
dist/                     user service and sudoers drop-in
```

## License

The source code in this repository is licensed under the MIT License; see
[LICENSE](LICENSE).

Third-party components and their licences are listed in
[THIRD_PARTY.md](THIRD_PARTY.md).
