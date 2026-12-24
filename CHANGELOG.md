# Changelog

## 0.2.0

### Breaking

- `--json` runs that change nothing for lack of `--confirm` exit with code 3.
- Raising a Small bucket's quota and `trusted-sources clear` need `--confirm`.
- A saved SSH key name used twice is refused.
- `whoami` exits with an error when a saved token is refused.
- `apps domains add` (on the edge) and `apps domains edge … on` show the price and need `--confirm`.
- A cut-off answer is an error, not success.

### Other changes

- `apps vps create` without account credit prints the payment page and says the order is waiting for payment.
- A paid order that got no answer, or was refused for lack of credit, names the idempotency key to use again.
- Slices are found by name in every workspace.
- `webhooks set` takes all events. `volumes backups` shows sizes. `games backups list` lists all backups.
- Snapshot orders in another city than the snapshot are refused with the right city. The storage server price says the volume is extra.
- `update` leaves npm and pipx installs to their package manager; a Windows ARM64 build is published. The npm launcher ends with the signal that stopped the program.
- Billing is per started hour, from creation until deletion.
- A command that got no readable answer after a change says it may have been saved, and names the idempotency key when it sent one.
- `slices logs` without `--follow` reads further pages instead of stopping after the first.

## 0.1.58

First release on GitHub, npm (`@hostwolf/cli`) and PyPI (`hostwolf-cli`). Release notes for every version: <https://app.hostwolf.net/developers/changelog>.
