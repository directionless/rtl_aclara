# rtl_aclara

Decodes the radio transmissions of Aclara STAR water-meter MTUs (FCC ID
LLB09010B1W, 450-470 MHz) with an RTL-SDR stick.

**Status: proof of concept.** It finds the meters' bursts in a sample stream
from `rtl_tcp` and decodes them. For every message that passes its CRC it
can write a JSON line (`-o`) and update Prometheus metrics
(`-metrics-addr`); both are off unless asked for. There is no MQTT output
yet, and these docs are not yet written for someone starting from nothing.

## Try it

Build (Go 1.23 or later, no other dependencies):

```bash
make
```

`go build ./cmd/rtl_aclara` works too. The only difference is how the
version reads: `make` bakes in what `git describe --tags --always --dirty`
says, and a plain `go build` leaves it to the Go toolchain, which says the
same in its own form. `make linux-amd64` cross-compiles a static binary for
a Linux machine.

Run `rtl_tcp` on the machine with the stick, then:

```bash
./rtl_aclara -freq 467362500 -o - -v
```

- `-freq` is the frequency in Hz printed on your MTU's label as F1. It differs
  per utility.
- `-server host:port` if `rtl_tcp` isn't on `127.0.0.1:1234`.
- `-o` writes one JSON line per message: `-o -` or `-o stdout` to standard
  output, anything else is a file to append to. Without it no JSON is
  written.
- `-metrics-addr` serves Prometheus metrics at `/metrics` on that address,
  for example `:9110`. Without it nothing listens.
- `-id` limits the output, JSON and metrics, to one MTU ID (the number on
  the label); repeat it for several. Without it every meter heard is output.
- `-gain` sets a fixed tuner gain in dB; the default is automatic.
- `-v` logs every burst that didn't decode, and a status line each minute,
  to standard error.
- `--version` prints the version and exits. The same line is logged at
  startup.

With none of `-o`, `-metrics-addr` and `-v` there would be nothing to see,
so the program says so and exits.

Meters transmit only a few times a day, so expect to wait.

It also decodes capture files, as `rtl_433 -S all` saves them:

```bash
./rtl_aclara -o - captures/waterscan-f1/*.cu8
```

## JSON output

One line per message that passed its CRC, where `-o` says. A reading:

```json
{"heard_time":"2026-08-09T05:50:08.685Z","mtu_id":12345678,"message":"reading","reading":123456,"reading_bits":24,"port":1,"meter_time":"2026-08-09T03:00:00Z","meter_age_s":10208.685,"usage_newest_first":[1,5,1,2,2,0,0,1,4,0,0],"flags":"0a a5 08","hex":"0a41204e61bc006a1230003ca50840e201512102100400","known_type":true,"crc_ok":true,"offset_hz":-5793,"burst_ms":53.5,"level_db":-1.9,"noise_db":-16.6}
```

Every field is either something the meter sent, read straight out of the
message's bytes, or something this program added on receiving it. The two
tables keep them apart.

### Sent by the meter

These are in the message itself. The program only unpacks them; it doesn't
work any of them out.

| Field | Meaning |
|---|---|
| `mtu_id` | The MTU ID, as printed on the label |
| `message` | The message's type, from its second byte: `reading`, `short` (a second, short message on the F2 frequency) or `unknown` (a good CRC but a layout we don't know; only `hex` is of use) |
| `reading` | The register's own count, in the register's unit (ours is cubic feet). Reading messages only, like the next five |
| `reading_bits` | How wide the meter made the reading: 8, 16, 24 or 32 bits |
| `port` | 1, or 2 for the second register on an MTU that has two. Such an MTU sends the second reading 60 s after the first, under the same `mtu_id` |
| `meter_time` | The date and hour by the meter's own clock, which looks like UTC; always on the hour. We take it to be when the reading was taken. Missing for the few MTUs that send no date |
| `usage_newest_first` | Eleven small numbers the meter sends with every reading: what the register counted in each of the eleven hours up to the reading, newest first, in the reading's unit. The program doesn't derive these from readings; a message carries them whole, so one message is enough to get them. Six are new in each message and five repeat the message before. (On a few meters, those with `97` as the first byte after the date in `hex`, the values may cover something else) |
| `flags` | Bytes 0, 12 and 13 of the message in hex. Mostly not understood |
| `hex` | The whole message after the sync word, without the CRC, each byte with its bits put back in order |

That a field is sent by the meter is certain. What it means is, for
`meter_time`, `port` and `usage_newest_first`, inferred from captures and
not taken from any document; `docs/problem-statement.md` has the evidence.

### Added by this program

| Field | Meaning |
|---|---|
| `heard_time` | When this program heard the message. This machine's clock, UTC, to the millisecond. Not set when decoding capture files |
| `meter_age_s` | How old the reading was when it was heard, by the meter's account, in seconds. For a message with a `meter_time` the program computes it: `heard_time` minus `meter_time`. The MTUs that send no date send a count of seconds since the reading instead; for those it is that count, as the meter sent it |
| `file` | The capture file, when decoding files |
| `known_type` | Whether the message's length came from the table of known types (otherwise: the first length whose CRC fitted) |
| `crc_ok` | Whether the meter's checksum fitted. Always true; messages that fail are not output |
| `offset_hz` | Carrier offset from the tuned frequency, as measured. Mostly the stick's own error |
| `burst_ms` | Length of the burst, as measured |
| `level_db`, `noise_db` | The burst's level and the noise floor at the time, as measured, in dB relative to full scale |

### Which time to use

A meter takes a reading every six hours and sends it once, some time in the
six hours after. So `meter_age_s` is normally between zero and 21,600, and
`heard_time` minus `meter_age_s` is when the reading was taken.

Don't trust that blindly. A few meters' clocks are hours ahead, which shows
as a negative `meter_age_s`: the meter claims a reading from the future.
(Five of the 64 MTUs with a date heard here.) The count of seconds from MTUs
without a date doesn't depend on the meter's clock being set, so it is the
more reliable of the two. When decoding capture files there is no
`heard_time`, so `meter_age_s` only appears for those MTUs.

## Metrics

Off unless `-metrics-addr` is given.

Per meter (only the meters `-id` lets through, or all of them). The reading
and the meter timestamp are what the meter sent; the other timestamps and
the level are this program's:

| Metric | Labels | Meaning |
|---|---|---|
| `aclara_mtu_reading` | `mtu_id`, `port` | Last reading heard: the register's own count, in the register's unit. `port` is 1, or 2 for the second register on MTUs that have two |
| `aclara_mtu_reading_heard_timestamp_seconds` | `mtu_id`, `port` | When that reading was heard, by this machine's clock. The JSON `heard_time` |
| `aclara_mtu_reading_meter_timestamp_seconds` | `mtu_id`, `port` | The date and hour the meter put in that reading's message. The JSON `meter_time`. Absent for MTUs that send no date |
| `aclara_mtu_reading_meter_age_seconds` | `mtu_id`, `port` | How old that reading was when it was heard, by the meter's account; fixed at that moment. The JSON `meter_age_s`: heard minus meter time, or the count of seconds that MTUs without a date send instead. Negative when the meter's clock is ahead |
| `aclara_mtu_last_seen_timestamp_seconds` | `mtu_id` | When the meter was last heard, whatever the message |
| `aclara_mtu_frames_total` | `mtu_id`, `message` | Messages decoded, by kind (`reading`, `short`, `unknown`) |
| `aclara_mtu_level_dbfs` | `mtu_id` | Signal level of the meter's last message |

About the processing (always every meter, whatever `-id` says):

| Metric | Labels | Meaning |
|---|---|---|
| `rtl_aclara_samples_total` | | Samples read from `rtl_tcp`. Its rate should equal the sample rate; less means samples are being lost |
| `rtl_aclara_noise_floor_dbfs` | | Noise floor. A jump means the gain moved or something is interfering |
| `rtl_aclara_bursts_total` | `result` | Bursts detected, by what became of them: `decoded`, `bad_crc`, `no_sync`, `no_modulation` |
| `rtl_aclara_last_frame_timestamp_seconds` | | When anything last decoded. Good for a "the radio has gone deaf" alert |

About the process, under the names the Prometheus Go client uses:
`process_cpu_seconds_total`, `process_resident_memory_bytes` (Linux only),
`process_start_time_seconds`, `go_goroutines`, `go_memstats_alloc_bytes`,
`go_memstats_sys_bytes`, `go_info`.

A meter appears once it has been heard and stays until the program restarts.
Nothing is saved to disk, so after a restart a meter has no series until it
transmits again.

## What's here

| Path | What |
|---|---|
| `cmd/rtl_aclara/` | The program: flags, wiring, output |
| `Makefile` | `make`, `make linux-amd64`, `make test`: the Go commands, with the version baked in |
| `demod/` | Samples to bits: burst detection and FSK demodulation |
| `frame/` | Bits to fields: sync word, CRC, message layout |
| `rtltcp/` | A small `rtl_tcp` client |
| `output/metrics/` | The Prometheus metrics |
| `reference/decode_cu8.py` | The original decoder, in Python. The Go code is a port of it, and a test checks that they agree |
| `docs/problem-statement.md` | The signal format and how it was worked out |
| `docs/design/` | The design for where this is going |
| `docs/fcc/` | Where the FCC documents go (not in git) |
| `captures/` | Real captures (not in git) |

## Tests

```bash
go test ./...
```

Some tests need real captures and are skipped without them:

```bash
ACLARA_CAPTURES=$PWD/captures/waterscan-f1 go test ./cmd/rtl_aclara
```
