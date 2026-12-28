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
  same window shows the live `scrcpy` video once the phone is unlocked. Press the
  key again, or close the window, to cancel while it is connecting. Other windows move over for
  it and back when it closes. Closing the panel locks the phone if `phone up`
  unlocked it.
- **Notifications**: phone notifications become `bread.phone.notification`
  events. A Lua module chooses which apps pop up on the desktop. Tapping a
  popup opens that notification's app on the phone and raises the phone panel.
  Action buttons and reply fields appear where the phone app exposes them.
- **Unlock**: with a saved PIN, opening unlocks the phone, and closing locks it.
- **Bread events and commands**: `bread.phone.*` events and
  `bread.command.phone.*` commands, plus a breadbar widget.

## How it connects

1. `phone daemon` (a user service) advertises the link over Bluetooth LE at a
   100 ms interval. The phone's companion waits for the paired laptop, which
   works while the phone's screen is off.
2. `phone up` asks the phone to join a Wi-Fi Direct group, preferring 5 GHz
   (5180 or 5745 MHz, or the same channel as the current station, falling back
   to 2.4 GHz). The phone gets a DHCP lease from the laptop.
3. `adb` connects over that link and `scrcpy` opens the panel.

The phone keeps its normal internet. The laptop's own Wi-Fi is taken over for
the session and handed back on `phone down`, rejoining the same network it was
on. When the laptop is only online through Wi-Fi, expect a short dropout on
opening and closing.

## Installation

Packages on BOS/Arch: `wpa_supplicant`, `dnsmasq`, `bluez`, `bluez-utils`,
`iw`, `android-tools`, `scrcpy`, `libsecret`, `libnotify`, `zenity`, `ufw`,
`go`, `ufw`.

```
go build -o phone ./cmd/phone
phone setup
```

`phone setup` installs `~/.local/bin/phone`, the icon, and the user service,
and prints the one `sudo install` command for `/etc/sudoers.d/breadpair` (from
`dist/sudoers.d-breadpair`, adjusted to the phone binary path) if needed.

The panel uses a patched `scrcpy` so the Slint loading screen and the video
share one window. Build it once from a scrcpy 5.1 source checkout:

```
panel/build.sh /path/to/scrcpy-5.1
```

This installs `~/.local/lib/breadpair/scrcpy` and `libbreadpair_panel.so`.

Phone setup, once:
1. `make -C android && adb install -r android/breadpair-companion.apk`.
2. Enable Developer options and USB debugging, plug in, allow this computer.
3. `phone pair` shares the key, grants the companion's permissions and turns
   on its notification listener. `phone setup` does this for you when the phone
   is on USB.
4. Optional: `phone pin` saves the unlock PIN in the keyring (`phone pin
   forget` removes it). The PIN is only tried once and removed if it fails.

After the phone restarts, plug it in and run `phone prepare` once. That makes
`adb` listen on port 5555 until the next restart. Unknown computers still need
approval on the phone.

The notification popup policy lives in `~/.config/bread/modules/phone-notifications.lua`.
The breadbar widget example is `examples/phone-widget.lua`.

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
internal/session          up/down, scrcpy, Wi-Fi restore
internal/wifi             wpa_supplicant, Wi-Fi Direct group, firewall
internal/ble              BlueZ GATT peripheral and advertisement
internal/link             encrypted messages (AES-GCM, shared with Link.java)
internal/unlock           PIN unlock through the lock screen
internal/pairing          USB pairing and adb prepare
internal/setup            phone setup and doctor
internal/panel            the single-window loader and patched scrcpy launch
panel/                    Slint loading screen, C glue and scrcpy patch
android                   companion app, built with aapt2 and d8
examples/                 bread Lua modules
dist/                     user service and sudoers drop-in
```
