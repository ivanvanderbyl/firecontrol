# FireControl

**Put your Escea gas fireplace in the Apple Home app.**

FireControl runs on a small always-on computer, such as a Raspberry Pi, and makes your Escea fireplace show up in Home as a thermostat. Turn the fire on and off, set the temperature and keep an eye on the room from your phone, or use Siri through the Home app.

<p align="center">
  <img src="docs/images/home-app-off.png" width="220" alt="The Fireplace in the Apple Home app, switched off, with the room at 22.0 degrees">
  <img src="docs/images/home-app-modes.png" width="220" alt="The Home app mode picker showing Off, Heat and Auto">
  <img src="docs/images/home-app-heat.png" width="220" alt="The Home app in Heat mode, heating to 25.0 degrees">
  <br>
  <sub>The fireplace in the Home app: off, with the room temperature; choosing Off, Heat or Auto; and heating to 25.0°.</sub>
</p>

> [!NOTE]
> FireControl is an unofficial, independent project. It is not made, endorsed or supported by Escea or Apple. It has so far only been run with one Escea fireplace and a Raspberry Pi 5.

## Why use it

- **It is a normal Home accessory.** Add it once with a setup code, then use it from the Home app and Siri like any other thermostat.
- **Heat mode holds the room at your temperature.** When the room rises above the target, the fire is switched off; when the room cools below it, the fire is relit. Auto mode runs the fire continuously, as the fireplace does by itself.
- **The fire is switched off 2 hours after it was turned on,** in both modes, so a fire turned on and forgotten does not burn on. Turn it on again for another 2 hours. This only works while FireControl is running; see the details below.
- **It tells you when it can't reach the fireplace.** After a power cut, or if the fireplace stops answering, the Home app shows No Response instead of a state that may be wrong.
- **It recovers by itself.** It starts before the network is up, finds the fireplace again if it comes back on a new IP address, and keeps the pairing across restarts and upgrades.
- **No cloud service.** FireControl talks to the fireplace over your local network, and the Home app talks to FireControl.

## Install

You need an Escea fireplace that the Escea app controls over your local network, and an always-on machine on the same network.

### Raspberry Pi OS, Debian and Ubuntu

Download the `.deb` for your machine from the [Releases page](https://github.com/ivanvanderbyl/firecontrol/releases), then install it with `apt`:

| Machine | Package |
| --- | --- |
| 64-bit Raspberry Pi OS (Raspberry Pi 3, 4, 5 and Zero 2 W), or Debian or Ubuntu on a 64-bit ARM board | `arm64` |
| 32-bit Raspberry Pi OS (including Raspberry Pi 1 and Zero) | `armhf` |
| Debian or Ubuntu on an Intel or AMD computer | `amd64` |

Run `dpkg --print-architecture` if you are not sure which one you have.

```bash
sudo apt install ./firecontrol_<version>_arm64.deb
```

The package installs `firecontrol`, sets up its systemd service, starts it, and creates a random HomeKit setup code. It prints the code at the end of the install. You can read it again whenever you like:

```bash
sudo cat /etc/default/firecontrol
```

To upgrade, install the newer `.deb` the same way. The setup code and the pairing are kept, and so is your choice if you have run `sudo systemctl disable firecontrol`.

To remove it, run `sudo apt remove firecontrol`. That stops the service and keeps the setup code, and installing again starts it again. `sudo apt purge firecontrol` also deletes the setup code, but still keeps the pairing in `/var/lib/firecontrol`, so installing again does not mean adding the fireplace to the Home app again. To forget the pairing as well, run `sudo rm -rf /var/lib/private/firecontrol /var/lib/firecontrol` and remove the accessory in the Home app.

**If you installed FireControl by hand before.** A copy of the service in `/etc/systemd/system` overrides the packaged one, so the package replaces only files that are exactly what this project used to tell people to install, and leaves everything else alone:

- `/etc/systemd/system/firecontrol.service`, when it runs `/usr/local/bin/firecontrol start-homekit-accessory --data-dir /var/lib/firecontrol`, is moved to `firecontrol.service.pre-package`.
- A drop-in in `/etc/systemd/system/firecontrol.service.d/` that only swaps in `/usr/local/bin/firecontrol --debug start-homekit-accessory --data-dir /var/lib/firecontrol` is renamed to end in `.pre-package`. Debug logging is switched on by `FIRECONTROL_DEBUG=true`, which the package adds to `/etc/default/firecontrol`.
- Your setup code in `/etc/default/firecontrol` and your pairing in `/var/lib/firecontrol` are not changed.

At the end of the install, the package asks systemd which program the service will run. If that is not `/usr/bin/firecontrol`, because a unit or drop-in of yours was left alone, it prints the program, names the files that decide it, and what to edit. Then run `sudo systemctl daemon-reload && sudo systemctl restart firecontrol`. To check at any time:

```bash
systemctl show firecontrol -p ExecStart -p FragmentPath -p DropInPaths
```

The old copy at `/usr/local/bin/firecontrol` is never removed by the package, and it comes first in your `PATH`. Delete it yourself only once that command shows `/usr/bin/firecontrol`; until then the service may be running it.

### macOS (Homebrew)

```bash
brew install ivanvanderbyl/tap/firecontrol
```

Homebrew does not set FireControl up as a background service. Run it in a terminal and leave the terminal open, choosing your own 8-digit setup code:

```bash
firecontrol start-homekit-accessory --homekit-pin 31415926
```

The cask is not signed or notarized by Apple, so it removes the macOS quarantine flag from the binary after installing. Homebrew 6 and later asks you to trust taps that are not its own. Installing with the full name above trusts just this one cask, so no extra step is needed. Uninstall with `brew uninstall --cask firecontrol`.

The cask was installed and uninstalled on one Mac (Apple silicon, macOS 26, Homebrew 7.0.20), from a local copy of the release archive, and `firecontrol --version` ran. Running the accessory on a Mac has not been tried.

### From source

You need Go 1.27.

```bash
git clone https://github.com/ivanvanderbyl/firecontrol.git
cd firecontrol
go build -o firecontrol ./cmd
./firecontrol start-homekit-accessory --homekit-pin 31415926 --data-dir ./data
```

## Add the fireplace to the Home app

1. Make sure FireControl is running and the fireplace is on the same network.
2. In the Home app, choose Add Accessory, then More options, then Fireplace.
3. Enter the 8-digit setup code. With the `.deb` package, it is in `/etc/default/firecontrol`.

The setup code is only used while adding the accessory. Pick your own with `--homekit-pin` or `FIRECONTROL_HOMEKIT_PIN`, and avoid the default, `00102003`, which is public: anyone on your network could pair first. FireControl warns when the default is used, and refuses codes that HomeKit considers too easy to guess, such as `12345678`.

## Using it

The fireplace appears as a thermostat called Fireplace, with the room temperature and a target temperature of up to 30°. It has two heating modes. The mode you chose is remembered. `--overtemp=false` makes Auto the starting mode.

| Mode in the Home app | What the fire does |
| --- | --- |
| **Off** | The fire is switched off. |
| **Heat** (the default) | Heats to the target with Overtemp Shut Off: when the room rises above the target the fire is switched off, and once the room cools below the target it is relit, after at least 5 minutes off. |
| **Auto** | Runs continuously at the target, as the fire does by itself. |

Escea's own Overtemp Shut Off Mode, set on the remote, keeps the pilot lit instead of switching the fire off, and can be used as well.

### What to know with a gas fire

- **Idle, not off.** While Heat holds the fire off, the tile shows Heat but idle.
- **Cancelling a relight.** Turning the fireplace off in the Home app cancels the relight. Pressing Off on the fireplace's own remote does not: the fire is already off, so FireControl cannot see the button press, and it still relights the fire.
- **Only a fire Heat switched off.** Heat only relights a fire it switched off itself. It never relights after the fire fails to answer a request, or after FireControl restarts.
- **One program at a time.** Other `firecontrol` commands on the same machine use the same UDP port. Running one while the service holds the fire off can make a request fail, which also cancels the relight.
- **The 2-hour limit.** In both modes the fire is switched off for good 2 hours after it was turned on. The 2 hours include the time Heat holds the fire off, and Heat does not relight the fire with less than 10 minutes of them left. Changing the mode while the fire is lit keeps it burning and does not restart the 2 hours.
- **A fire lit from its remote** runs in the mode last chosen in the Home app, with the same 2 hours.
- **Restarts.** The start of the 2 hours is saved in the data directory, so they carry on if FireControl restarts. If it was not running when the fire was turned off, for example because its machine was off, it still has the old start. When it next finds the fire lit more than 2 hours after that start, it switches the fire off once. Turn the fire on again in the Home app.

### When the Home app shows No Response

- If the fireplace stops answering, for example after a power cut, the Home app shows No Response once the last status is more than 75 seconds old. FireControl searches for the fireplace again, in case it came back on a new IP address.
- If the machine running FireControl shuts down cleanly, it withdraws the accessory from the network and the Home app shows No Response. If it loses power, the Home app shows No Response once it can no longer reach the accessory. In both cases the Home app can't tell whether the fireplace or this machine is down.

## Settings

With the `.deb` package, the service reads `/etc/default/firecontrol`. Set the options below there, then run `sudo systemctl restart firecontrol`. To pass other options, set `FIRECONTROL_ARGS`, for example `FIRECONTROL_ARGS="--serial 107757"`.

| Option | Environment variable | What it does |
| --- | --- | --- |
| `--homekit-pin` | `FIRECONTROL_HOMEKIT_PIN` | The 8-digit setup code to enter in the Home app. |
| `--data-dir` | `FIRECONTROL_DATA_DIR` | Stores the HomeKit identity and pairings. Keep it between restarts, or the Home app loses the accessory and it must be removed and added again. The service uses `/var/lib/firecontrol`. Without the option, it is `firecontrol` in your user config directory. |
| `--overtemp` | `FIRECONTROL_OVERTEMP` | Heat is the starting mode; `--overtemp=false` starts in Auto. A mode chosen in the Home app overrides it. |
| `--serial`, `--pin` | | With one fireplace on the network, neither is needed. With several, pass the serial and PIN that `firecontrol search` prints. |
| `--debug` | `FIRECONTROL_DEBUG` | Logs every request the Home app sends. The flag goes before the command: `firecontrol --debug start-homekit-accessory`. |
| `--ip` | | The fireplace's IP address, which skips the broadcast search. Use it if broadcasts don't reach the fireplace. It needs `--serial`. |
| `--interface` | | The network interface to advertise the accessory on, such as `eth0`. Repeat for several. Default: all. |
| `--homekit-port` | | The TCP port of the accessory. 0, the default, picks a random port. |

FireControl keeps searching until the fireplace answers, so it can start before the network is up. To see every request the Home app sends, run `firecontrol --debug start-homekit-accessory`, or set `FIRECONTROL_DEBUG=true` in `/etc/default/firecontrol` for the service.

With the `.deb` package, follow the log with `journalctl -u firecontrol -f`, and manage the service with `sudo systemctl status firecontrol`, `restart` and `stop`.

**Upgrading from a version that had no `--data-dir`.** It kept the pairings in a `db` directory under its working directory, and this version does not read them. Remove the accessory in the Home app and add it again.

## Command line

The other commands control the fireplace directly, so use them with care.

```bash
firecontrol search                           # find fireplaces on the network
firecontrol status --ip 192.168.1.50         # show the state of a fireplace
firecontrol power-on --ip 192.168.1.50
firecontrol power-off --ip 192.168.1.50
firecontrol set-temp --ip 192.168.1.50 --temp 22
firecontrol --help
```

## About the project

FireControl was largely built by reverse engineering the wire protocol the Escea iOS app uses to talk to the fireplace over the local network, with the help of [Escea's LAN communications specification](docs/630260_3.Escea.Fireplace.LAN.Comms.Spec.pdf). Releases are built with GoReleaser; see [docs/releasing.md](docs/releasing.md).

> [!CAUTION]
> This controls a gas fireplace. Use it at your own risk. **No warranty of any kind is provided**, and the author is not liable for damage or injury.

Apple, Home, HomeKit and Siri are trademarks of Apple Inc. Escea is a trademark of its owner. FireControl is released under the [MIT license](LICENSE).
