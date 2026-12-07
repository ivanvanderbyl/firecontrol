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
- The accessory has an **Off at Target Temperature** switch. When it is on and the fire is running, the fire is switched off the first time the room temperature rises to the target, and it stays off until you turn it on again. It starts off, is remembered across restarts, and does nothing when the fire is turned on in a room that is already warm. Escea fires also have a built-in "Overtemp Shut Off Mode", set on the remote, that turns the burners off above the target and relights them when the room cools.
- To see every request the Home app sends, run `firecontrol --debug start-homekit-accessory`.

To run it as a service, copy the binary to `/usr/local/bin/firecontrol`, then:

```bash
echo FIRECONTROL_HOMEKIT_PIN=31415926 | sudo tee /etc/default/firecontrol
sudo cp firecontrol.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now firecontrol
journalctl -u firecontrol -f
```
