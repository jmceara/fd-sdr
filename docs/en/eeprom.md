# Renaming a dongle (the EEPROM identity)

[← README](../../README.md) · *[Português](../pt/eeprom.md)*

Package `eeprom` changes the identity an RTL-SDR dongle announces on USB: its **serial number** and, if wanted, its
**manufacturer** and **product** texts. Identical dongles ship with the same serial (often `00000001`), so a program told
"use dongle 00000001" cannot know which of two it means. A unique serial is the only identity that survives moving a
cable to another USB port, and it is how the applications built on this library are told which dongle to use.

The library never changes the dongle by itself: it runs the external **`rtl_eeprom`** program (part of librtlsdr, GPL, used
only as a separate process) when an application asks for it.

## The risks, plainly

- It **writes the EEPROM of the dongle itself**, not a setting of this computer. A wrong or interrupted write can leave the
  dongle with a wrong identity or, in the worst case, one that no program recognises.
- The new serial appears only after the dongle is **unplugged and plugged in again**.
- Other software configured with the old serial will no longer find the dongle.
- There is no undo except writing the old values again. The library saves the whole EEPROM to a file first and prints the
  command that restores it (`rtl_eeprom -d N -w file`).

## Safeguards (enforced by the package, not by the interface)

1. **The tool must exist.** `eeprom.Find` looks in `PATH`, next to the running program and in the usual places (Windows:
   folders called `rtl-sdr…` under the drive root, Program Files, the user profile and its Downloads; Linux: `/usr/local/bin`,
   `/opt/rtl-sdr/bin`, `~/.local/bin`). Without it `Check` and `Apply` fail with `ErrNoTool` and `Status` carries an install hint
   for the system (`sudo apt install rtl-sdr`, the Osmocom or RTL-SDR Blog Windows zip, `brew install librtlsdr`).
2. **The dongle must be free.** `Service.Check` refuses when the application's own modules hold it, when a program known to
   hold dongles runs (dump1090, readsb, rtl_*, SDR++, …; Linux reads `/proc`, Windows `tasklist`) or when the dongle does not
   open with this library's own driver. A holder that is a module of the application can be stopped by the application when
   the person agrees (`CheckRequest.Release`).
3. **A ticket and a typed confirmation.** `Check` returns a single-use ticket (5 minutes) only when the dongle is free;
   `Apply` needs the ticket and the person's confirmation, which must equal the serial the dongle will have. The free test
   runs again right before the write.
4. **Backup, minimal write, read-back.** The whole EEPROM is dumped to `<Dir>/eeprom-<time>-<serial>-dev<N>.bin` (`rtl_eeprom -r`);
   only the fields that change are written; the EEPROM is read again and compared. `-g`, `-w` and `-b` of `rtl_eeprom` are never used.
5. **No duplicate serial** among the attached dongles (letter case ignored) and a serial of **1 to 8 letters or digits**.
   Manufacturer and product: 1 to 24 letters, digits, spaces, dots, dashes or underscores. The EEPROM holds more, but these
   values are accepted by every program that lists dongles and cannot be mistaken for a command-line option.
6. **The list must still match.** The dongle at that library index must still have the serial the person saw, both in the
   application's list and in the EEPROM read, otherwise nothing is written.

## Using it from an application

```go
svc := &eeprom.Service{
    Dir:   "/var/lib/app/eeprom-backup",
    Units: func() []eeprom.Unit { /* the RTL-SDR units of your device manager, with Owner/Ours/External */ },
    Rescan: func(ctx context.Context) { manager.Discover(ctx) },
    Release: func(ctx context.Context, u eeprom.Unit) error { /* stop your own module that holds it */ },
    OnRenamed: func(oldSerial, newSerial string) []string { /* point your configuration at the new serial */ },
}
mux.Handle("/api/devices/identity/", http.StripPrefix("/api/devices/identity", svc.Handler()))
```

The handler serves `GET /status`, `POST /check`, `POST /apply` and `POST /verify`; errors are
`{"error": code, "message": text}`. It does not authenticate: mount it behind your own login. `OnRenamed` runs when the new
serial is seen after the replug (`Verify`, or `Reconcile` called by the application when it lists dongles); the pending renames
are kept in `<Dir>/pending-renames.json`, so they survive a restart.

## Tests

The tests never touch hardware: `rtl_eeprom` is replaced by this test binary run again as a fake (output format copied from a
real run), plus in-process injection of the process list and of the open attempt.
