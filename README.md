# FireControl

FireControl implements a package and CLI for controlling Escea fireplaces in Australia and New Zealand.

It was largely implemented by reverse engineering the wire-protocol used by the Escea iOS app to communicate with the fireplace over the local network.


> [!CAUTION]
> This is not an official project endorsed by Escea. It is a reverse-engineered implementation of the wire protocol used by the Escea iOS app to communicate with the fireplace over the local network.
>
> It is controlling a fireplace, so use it at your own risk. If it burns your house down, it's not my fault.
>
> **Absolutely no warranty is provided.**

## Usage

```bash
firecontrol --help
```

## HomeKit integration

`firecontrol start-homekit-accessory` finds the fireplace on the local network and serves it to HomeKit as a thermostat. Run it on an always-on machine on the same network as the fireplace, such as a Raspberry Pi.

```bash
firecontrol start-homekit-accessory --homekit-pin 31415926 --data-dir /var/lib/firecontrol
```

- With one fireplace on the network, no `--serial` or `--pin` is needed. With several, pass the serial and PIN that `firecontrol search` prints. If broadcasts don't reach the fireplace, pass `--ip` with `--serial` instead.
- `--homekit-pin` is the 8-digit code you enter in the Home app (Add Accessory, More options, then Fireplace). It can also come from `FIRECONTROL_HOMEKIT_PIN`. Pick your own: the default, `00102003`, is public, so anyone on your network could pair first, and the command warns when it is used.
- `--data-dir` stores the accessory's HomeKit identity and pairings. Keep it between restarts, or the Home app loses the accessory and it must be removed and added again.
- Upgrading from a version that had no `--data-dir`: it kept the pairings in a `db` directory under its working directory, and this version does not read them. Remove the accessory in the Home app and add it again.
- The command keeps searching until the fireplace answers, so it can start before the network is up.
- If the fireplace stops answering, for example after a power cut, the Home app shows No Response once its last status is more than 75 seconds old, instead of a stale state. The command searches for the fireplace again in case it came back on a new IP address.
- If the machine running the command shuts down cleanly, it withdraws the accessory from the network and the Home app shows No Response. If it loses power, the Home app shows No Response once it can no longer reach the accessory. In both cases the Home app can't tell whether the fireplace or this machine is down.
- The thermostat has two heating modes in the Home app. The mode is remembered; `--overtemp=false` makes Auto the starting mode.
  - **Heat** (the default) heats to the target with Overtemp Shut Off: when the room rises above the target the fire is switched off, and once the room cools below the target it is relit, after at least 5 minutes off. Escea's own Overtemp Shut Off Mode, set on the remote, keeps the pilot lit instead and can be used as well.
  - **Auto** runs continuously at the target, as the fire does by itself.
  - While Heat holds the fire off, the tile shows Heat but idle. Turning it off in the Home app cancels the relight. Pressing Off on the fireplace's remote does not: the fire is already off, so the command cannot see the button press, and it still relights the fire.
  - Heat only relights a fire it switched off itself, never after the fire fails to answer a request or this command restarts. Other `firecontrol` commands on the same machine use the same UDP port, so running one while the service holds the fire off can make a request fail, which also cancels the relight.
  - In both modes the fire is switched off for good 2 hours after it was turned on; turn it on again for another 2 hours. The 2 hours include the time Heat holds the fire off, and Heat does not relight the fire with less than 10 minutes of them left. Changing the mode while the fire is lit keeps it burning and does not restart the 2 hours.
  - A fire lit from its remote runs in the mode last chosen in the Home app, with the same 2 hours.
  - The start of the 2 hours is saved in `--data-dir`, so they carry on if the command restarts. If the command was not running when the fire was turned off, for example because its machine was off, it still has the old start: when it next finds the fire lit more than 2 hours after that start, it switches the fire off once. Turn the fire on again in the Home app.
- To see every request the Home app sends, run `firecontrol --debug start-homekit-accessory`.

To run it as a service, copy the binary to `/usr/local/bin/firecontrol`, then:

```bash
echo FIRECONTROL_HOMEKIT_PIN=31415926 | sudo tee /etc/default/firecontrol
sudo cp firecontrol.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now firecontrol
journalctl -u firecontrol -f
```
