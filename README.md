# rtl_aclara

> [!NOTE]
> This project, code and documentation alike, was generated with an LLM.
> It has been tested only as far as the status note below says.
> Caveat emptor: check it yourself before you rely on it.

Reads Aclara STAR water meters over the air with an RTL-SDR stick.

Many water utilities fit their meters with an Aclara radio unit (an "MTU",
such as FCC ID LLB09010B1W, or the newer 3451-103-XBW "RF 3400", FCC ID
LLB2019006) that transmits the meter's reading a few times a day on
a licensed frequency between 450 and 470 MHz. The transmissions aren't
encrypted. This program listens for them and gives you, for every meter in
range:

- the meter's reading, the same number as on its dial;
- how much it counted in each of the eleven hours before the reading;
- the meter's ID, as printed on its label.

It reads radio samples from `rtl_tcp` and writes JSON lines, serves
Prometheus metrics, and pushes the hourly history to a time-series
database. Each of those is off until you ask for it. It only listens; it
never transmits.

**Status: proof of concept.** It has decoded one neighbourhood's meters, on
one utility's frequencies, for a few days. A contributor has since added
the message layout sent by the newer RF 3400 MTUs, worked out from another
utility's meters (City of Austin Water); the two layouts report in
different units (see `reading` below). The message format was worked
out from captures, not from a specification, and parts of it are still
unknown; the code says which. There is no MQTT or Home Assistant output
yet.

## Why this isn't an rtl_433 decoder

`rtl_433` is where a meter decoder would normally go, and I tried that
first. It doesn't work, and not for a reason a device decoder can fix.

A device decoder in `rtl_433` is handed bits by `rtl_433`'s own
demodulator. For this signal that demodulator doesn't produce usable bits:

- **By default the burst isn't seen as FSK at all.** The two frequencies
  are only about 4 kHz apart, which is small against the 250 kHz the stick
  is sampling. `rtl_433` logs each burst as a single long on-off pulse, and
  nothing reaches an FSK decoder.
- **With `-Y minmax` it is seen as FSK, but too noisily.** The detector's
  output is full of glitches: on a strong, clean burst, 1424 of its 1903
  runs were one to three samples long. The bit slicer then returned 299 of
  the 339 bits, and the sync word wasn't among them.
- **The message is in there.** Reading that same detector output on a
  fixed 7231.5 bit/s clock, with a majority vote per bit, gives the message
  with a good CRC.

So the fix would be in how `rtl_433` filters a narrow FSK signal before
slicing it, which is a change to its core and beyond what I could offer as
a pull request. This was tested on `rtl_433` 25.02 and on one frame from a
nearby meter; weaker signals would fare no better.

`rtl_433` is still useful here. Its pulse detector triggers on these bursts
and `-S all` saves each one as raw samples, which is how the format was
worked out, and this program reads those files too.

Other projects don't cover this unit either. `rtlamr` decodes Itron
meters. The reports on other Aclara and Hexagram units
(<https://github.com/merbanan/rtl_433/discussions/2476>) describe a
different signal; only the CRC polynomial is the same.

## Try it

Build (Go 1.27.5 or later, no other dependencies):

```bash
make build
```

`go build ./cmd/rtl_aclara` works too. The only difference is how the
version reads: `make build` bakes in what `git describe --tags --always --dirty`
says, and a plain `go build` leaves it to the Go toolchain, which says the
same in its own form. `make dist` cross-compiles static Linux binaries
(amd64 and arm64) into `dist/`, the same files as on the releases page.

Or skip building: each [release](https://github.com/directionless/rtl_aclara/releases)
has static binaries for Linux on amd64 and arm64, with a `SHA256SUMS` file
and build provenance (`gh attestation verify <file> -R directionless/rtl_aclara`).

Run `rtl_tcp` on the machine with the stick, then:

```bash
./rtl_aclara -freq 467362500 -o - -v
```

- `-freq` is the frequency in Hz printed on your MTU's label as F1. It differs
  per utility.
- `-server host:port` if `rtl_tcp` isn't on `127.0.0.1:1234`.
- `-o` writes one JSON line per message: `-o -` or `-o stdout` to standard
  output, anything else is a file to append to. Without it none are
  written.
- `-hours-out` writes one JSON line per hour of history. It takes the same
  values as `-o` and is independent of it: give either, both, or send both
  to the same place. See "Hourly history" below.
- `-push-url` pushes each hour of history, with its own time, as InfluxDB
  line protocol. Also under "Hourly history". Without it nothing is pushed.
- `-metrics-addr` serves Prometheus metrics at `/metrics` on that address,
  for example `:9110`. Without it nothing listens.
- `-id` limits the output (JSON, metrics and pushes) to one MTU ID (the number on
  the label); repeat it for several. Without it every meter heard is output.
- `-gain` sets a fixed tuner gain in dB; the default is automatic.
- `-v` logs every burst that didn't decode, and a status line each minute,
  to standard error.
- `--version` prints the version and exits. The same line is logged at
  startup.

With none of `-o`, `-hours-out`, `-metrics-addr`, `-push-url` and `-v`
there would be nothing to see,
so the program says so and exits.

Meters transmit only a few times a day, so expect to wait.

It also decodes capture files, as `rtl_433 -S all` saves them:

```bash
./rtl_aclara -o - captures/waterscan-f1/*.cu8
```

## JSON output

There are two kinds of line, each with its own flag, told apart by
`record` if you send both to one place:

- `"record":"message"`, where `-o` says: one per message that passed its
  CRC. What was heard, as it was heard. This section.
- `"record":"hour"`, where `-hours-out` says: one per hour of a register's
  history, eleven for each reading message. See "Hourly history" below.

A reading message:

```json
{"record":"message","heard_time":"2026-08-09T05:50:08.685Z","mtu_id":12345678,"message":"reading","reading":123456,"reading_bits":24,"port":1,"meter_time":"2026-08-09T03:00:00Z","meter_age_s":10208.685,"usage_newest_first":[1,5,1,2,2,0,0,1,4,0,0],"flags":"0a a5 08","hex":"0a41204e61bc006a1230003ca50840e201512102100400","known_type":true,"crc_ok":true,"offset_hz":-5793,"burst_ms":53.5,"level_db":-1.9,"noise_db":-16.6}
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
| `reading` | The register's own count, in the register's unit. Reading messages only, like the next five. The unit depends on the meter, and nothing in the message says which it is: ours, which send `41` as the second byte of `hex`, count cubic feet; the RF 3400 MTUs, which send `49` there, count hundredths of a gallon |
| `reading_bits` | How wide the meter made the reading: 8, 16, 24 or 32 bits. Always 32 on `49` messages |
| `port` | 1, or 2 for the second register on an MTU that has two. Such an MTU sends the second reading 60 s after the first, under the same `mtu_id`. Always 1 on `49` messages, where no port flag is known |
| `meter_time` | The date and hour by the meter's own clock, which looks like UTC; always on the hour. We take it to be when the reading was taken. Missing for the few MTUs that send no date |
| `usage_newest_first` | Eleven numbers the meter sends with every reading: what the register counted in each of the eleven hours up to the reading, newest first, in the reading's unit (up to 15 on `41` messages; on `49` messages, in hundredths of a gallon, they can run into the tens of thousands). The program doesn't derive these from readings; a message carries them whole, so one message is enough to get them. Six are new in each message and five repeat the message before. (On a few meters, those with `97` as the first byte after the date in `hex`, the values may cover something else) |
| `flags` | Bytes 0, 12 and 13 of the message in hex. Mostly not understood. On `41` messages byte 13 carries the port and the reading's width; on `49` messages bytes 12 and 13 say which usage values are sent wide |
| `hex` | The whole message after the sync word, without the CRC, each byte with its bits put back in order |

That a field is sent by the meter is certain. What it means is, for
`meter_time`, `port` and `usage_newest_first`, inferred from captures and
not taken from any document; "The signal and how it's decoded" below says
where the evidence is.

### Added by this program

| Field | Meaning |
|---|---|
| `heard_time` | When this program heard the message. This machine's clock, UTC, to the millisecond. Not set when decoding capture files |
| `meter_age_s` | How old the reading was when it was heard, by the meter's account, in seconds. For a message with a `meter_time` the program computes it: `heard_time` minus `meter_time`. The MTUs that send no date send a count of seconds since the reading instead; for those it is that count, as the meter sent it |
| `file` | The capture file, when decoding files |
| `known_type` | Whether the message's length came from what is known of its type (otherwise: the first length whose CRC fitted) |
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

## Hourly history

A reading message carries more than the reading. With it come eleven usage
values, one for each hour before it. From the reading and those, the
program works out what the register showed at the end of each of those
hours. So a meter that reports every six hours gives an hourly record, and
since each message reaches back eleven hours, missing one message loses
nothing.

With `-hours-out`, each reading message gives eleven JSON lines, oldest
first:

```json
{"record":"hour","mtu_id":12345678,"port":1,"end_time":"2026-08-09T02:00:00Z","usage":5,"reading":123455,"time_from":"meter_time","heard_time":"2026-08-09T05:50:08.685Z"}
{"record":"hour","mtu_id":12345678,"port":1,"end_time":"2026-08-09T03:00:00Z","usage":1,"reading":123456,"time_from":"meter_time","heard_time":"2026-08-09T05:50:08.685Z"}
```

| Field | Meaning |
|---|---|
| `mtu_id`, `port` | Whose hour it is, as in the message line |
| `end_time` | When the hour ended |
| `usage` | What the register counted during the hour. Sent by the meter |
| `reading` | What the register showed at `end_time`. Worked out: the message's reading, less the usage of the hours after this one. The last of the eleven is the message's own reading |
| `time_from` | Where `end_time` comes from. `meter_time`: the meter's clock. `meter_age`: the MTU sends no date, so it is `heard_time` less the meter's count of seconds, and not on the hour |
| `heard_time`, `file` | When the message was heard, or the capture file it was in |

Things to know:

- **Hours repeat.** Messages come every six hours and each covers eleven,
  so five of a message's hours were in the one before, with the same
  `end_time`, `usage` and `reading`. Treat (`mtu_id`, `port`, `end_time`)
  as the key and let later lines overwrite earlier ones.
- **The times are the meter's.** A few meters' clocks are hours ahead, and
  their hours are then wrong by as much. For MTUs that send no date the
  times can differ by a second from one message to the next, so their
  repeats don't line up exactly.
- **Not every reading has hours.** There are none for the few meters whose
  usage values we don't understand (`97` as the first byte after the date
  in `hex`), nor, when decoding capture files, for MTUs that send no date.

### Pushing it to a database

Scraped metrics can't carry this: a scrape says what a value is now, and
these hours are in the past. So the program can push them instead.
`-push-url` takes a URL that accepts InfluxDB line protocol:

```bash
./rtl_aclara -freq 467362500 -id 12345678 -push-url http://127.0.0.1:8428/write
```

That URL is VictoriaMetrics' (its `/write` endpoint). InfluxDB and Telegraf
accept the same format. Each hour is one point, at `end_time`:

```
aclara_mtu_hourly,mtu_id=12345678,port=1 reading=123456i,usage=1i 1786244400000000000
```

In VictoriaMetrics that makes two series per register,
`aclara_mtu_hourly_reading` and `aclara_mtu_hourly_usage`, labelled
`mtu_id` and `port`. Repeated hours are sent again with the same time and
values, which these databases take as the same point.

Points are sent within ten seconds of the message. If the server can't be
reached they are kept in memory (up to 100,000) and tried again; a restart
loses them, but the next message brings most of them back. There is no
authentication yet, so this suits a database on the same machine or a
trusted network. Use `-id` to push only your own meter.

Decoding capture files with `-push-url` pushes their hours too, which is a
way to fill in history from old captures.

## Metrics

Off unless `-metrics-addr` is given. The metrics say what the state is now:
the latest reading and the health of the radio. The hour-by-hour history
isn't here; see "Hourly history" above.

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
| `rtl_aclara_push_points_total` | | Hourly points pushed, repeats included. Only with `-push-url`, like the next |
| `rtl_aclara_push_failures_total` | | Pushes that failed. The points are kept and tried again |

The ones every homelab service exports, for the shared Service dashboard:

| Metric | Labels | Meaning |
|---|---|---|
| `service_build_info` | `version`, `revision`, `goversion`, `goos`, `goarch` | Always 1. `version` is the release tag (or `git describe`, or `dev`); `revision` is the git commit |
| `service_last_activity_timestamp_seconds` | `activity` | When each part of the job last succeeded: `decode` when a message last passed its CRC (the same time as `rtl_aclara_last_frame_timestamp_seconds`), `push` when a push last worked or found nothing to send (only with `-push-url`). Each is absent until it first happens |

About the process, under the names the Prometheus Go client uses:
`process_cpu_seconds_total`, `process_resident_memory_bytes` (Linux only),
`process_open_fds` (Linux only), `process_max_fds`,
`process_start_time_seconds`, `go_goroutines`, `go_memstats_alloc_bytes`,
`go_memstats_sys_bytes`, `go_info`.

A meter appears once it has been heard and stays until the program restarts.
Nothing is saved to disk, so after a restart a meter has no series until it
transmits again.

## The signal and how it's decoded

In short:

| | |
|---|---|
| Frequencies | Two per utility, printed on the MTU's label as F1 and F2. F1 carries the readings |
| Modulation | Two-level FSK, about 2 kHz either side of the carrier, no line coding, 7231.5 bit/s |
| Burst | 5 ms of bare carrier, 94 alternating preamble bits, a 16-bit sync word, the message, 28 unexplained bits. 52 to 55 ms in all for a reading |
| Message | 23 to 26 bytes, each sent least significant bit first, ending in a CRC-16 (polynomial 0x1021, initial value 0xFFFF) |
| Content | MTU ID, the meter's date and hour, the reading, eleven hourly usage values. Not encrypted |
| Schedule | A reading every six hours, sent once at a random-looking time in the six hours after. A short second message follows on F2 60 s later |

Decoding goes in these steps:

1. **Find bursts.** Watch the signal level and cut out anything that rises
   well above the noise floor for 20 ms or more.
2. **Find the carrier.** The burst begins with bare carrier, which shows
   how far off-tune the stick is.
3. **Filter and demodulate.** Shift the burst to zero, low-pass it, and
   take the frequency at each sample.
4. **Recover the bit clock.** Fit a line through the points where the
   frequency crosses its midpoint, and read one bit at the middle of each
   bit period.
5. **Find the message.** Look for the sync word after the preamble, turn
   each byte round, and check the CRC.
6. **Read the fields.**

The detail lives next to the code it describes, so that it stays true:

| For | Read |
|---|---|
| The message layout byte by byte, what is verified, inferred or unknown, and the evidence | The package comment, in `frame/doc.go` |
| Steps 1 to 4 in full | The comment at the top of `demod/slice.go` |
| The whole decoder in one short Python file, standard library only | `reference/decode_cu8.py` |

`go doc ./frame` and `go doc ./demod` print the first two.

## What's here

| Path | What |
|---|---|
| `cmd/rtl_aclara/` | The program: flags, wiring, output |
| `Makefile` | `make help` lists the targets: build, the checks, and `make release-patch` (`-minor`, `-major`) |
| `.githooks/` | The checks that run on commit and push. Turn them on once per clone with `make hooks` |
| `.github/workflows/test.yml` | Runs the same checks on pushes to main and pull requests |
| `.github/workflows/release.yml` | Builds and publishes a release when `make release-*` pushes a tag |
| `demod/` | Samples to bits: burst detection and FSK demodulation |
| `frame/` | Bits to fields: sync word, CRC, message layout |
| `rtltcp/` | A small `rtl_tcp` client |
| `output/metrics/` | The Prometheus metrics |
| `output/lineproto/` | The push of hourly points as InfluxDB line protocol |
| `reference/decode_cu8.py` | The original decoder, in Python. The Go code is a port of it, and a test checks that they agree. It knows only the `41` layout |
| `docs/fcc/` | Where the FCC documents go (not in git) |
| `captures/` | Real captures (not in git) |

## Tests

```bash
make hooks   # once per clone: lint on commit, tests on push
make check   # everything CI runs
```

The linters come from `brew install golangci-lint actionlint zizmor`.

Some tests need real captures and are skipped without them:

```bash
ACLARA_CAPTURES=$PWD/captures/waterscan-f1 go test ./cmd/rtl_aclara
```
