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
- The command keeps searching until the fireplace answers, so it can start before the network is up.
- If the fireplace stops answering, for example after a power cut, the Home app shows No Response once its last status is more than 75 seconds old, instead of a stale state. The command searches for the fireplace again in case it came back on a new IP address.
- If the machine running the command shuts down cleanly, it withdraws the accessory from the network and the Home app shows No Response. If it loses power, the Home app shows No Response once it can no longer reach the accessory. In both cases the Home app can't tell whether the fireplace or this machine is down.
- The thermostat has two heating modes in the Home app. **Heat** (the default) heats to the target with Overtemp Shut Off: when the room rises above the target the fire is switched off, and once the room cools below the target it is relit, after at least 5 minutes off. It only relights a fire it switched off itself, never after the fire fails to answer a request or this command restarts. While held off, the tile shows Heat but idle; turning it off there cancels the relight. **Auto** runs continuously at the target, as the fire does by itself. In both modes the fire is switched off for good 2 hours after it was turned on; turn it on again for another 2 hours. The 2 hours include the time Heat holds the fire off, and carry on if the command restarts. Changing the mode while the fire is lit keeps it burning and does not restart the 2 hours. A fire lit from its remote runs in the mode last chosen in the Home app, with the same 2 hours. The mode is remembered; `--overtemp=false` makes Auto the starting mode. Escea's own Overtemp Shut Off Mode, set on the remote, keeps the pilot lit instead and can be used as well.
- To see every request the Home app sends, run `firecontrol --debug start-homekit-accessory`.

To run it as a service, copy the binary to `/usr/local/bin/firecontrol`, then:

```bash
echo FIRECONTROL_HOMEKIT_PIN=31415926 | sudo tee /etc/default/firecontrol
sudo cp firecontrol.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now firecontrol
journalctl -u firecontrol -f
```
