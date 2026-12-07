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

To run it as a service, copy the binary to `/usr/local/bin/firecontrol`, then:

```bash
echo FIRECONTROL_HOMEKIT_PIN=31415926 | sudo tee /etc/default/firecontrol
sudo cp firecontrol.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now firecontrol
journalctl -u firecontrol -f
```
