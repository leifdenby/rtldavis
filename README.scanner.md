# Scanner Tool

`freqscan` is a separate helper binary for exploring the Davis hop band with an RTL-SDR.

This repository also includes `freqcal`, a narrower calibration tool that brute-forces exact center frequencies around one or more seed frequencies and scores them using the real packet decoder.

It also includes `freqscope`, a fixed-frequency capture tool that plots signal amplitude over time and writes raw IQ samples to disk for later analysis.

It does not decode Davis packets. It scans a frequency band, builds an FFT-based spectrum over time, tries to detect short-lived pulse-like events, and keeps a candidate list of frequencies that may belong to a hop sequence.

The current implementation is exploratory. It is useful for visualizing activity and narrowing down likely frequencies, but it should not be treated as a definitive detector yet.

## What It Does

- Chooses a scan band from either:
  - a predefined region (`EU`, `US`, `NZ`)
  - an explicit frequency list via `-freqs`
  - explicit `-band-start` and `-band-end` overrides
- Tunes the RTL-SDR across one or more center frequencies to cover that band
- Computes FFTs over IQ samples
- Maintains two moving-average spectra:
  - a fast average
  - a slow baseline
- Detects pulse candidates from `fast - slow`, which is intended to emphasize transient spikes rather than continuous carriers
- Tracks candidate frequencies and tries to choose 5 approximately evenly spaced frequencies
- Optionally renders a terminal waterfall

## Current Detection Logic

The scanner has two phases.

1. Initial scan
   It scans for `-initial-scan-sec` seconds, builds a candidate list, and keeps the top `-top-n` candidates.

2. Cycle search
   From those candidates it tries to choose 5 frequencies with roughly even spacing, then keeps scanning while looking for repeated cycles with roughly even timing.

Important limitation:
The cycle detection and pulse detection are still under development. The waterfall is currently the most trustworthy output. The chosen frequencies should be treated as suggestions to test in the main receiver, not as final truth.

## Waterfall UI

When `-waterfall` is enabled, the scanner now runs in a TUI with separate panels:

- a status panel
- a controls panel
- a log panel
- a scrolling waterfall panel

Waterfall colors:

- grayscale background shows the fast averaged spectrum
- red marks the currently tracked candidate frequencies
- yellow marks bins that were newly added to the candidate set recently
- blue marks bins where the scanner thinks it detected a pulse in the current update

Amplitude scaling:

- the waterfall uses a fixed amplitude scale across timesteps
- the scale can be initialized with:
  - `-waterfall-min-db`
  - `-waterfall-max-db`
- while the TUI is running:
  - `[` lowers the displayed max dB
  - `]` raises the displayed max dB
- `q` quits the TUI

The log panel is where scanner events are written, for example:

- newly tracked candidate frequencies
- selected candidate sets
- device / tuning errors

Useful flags:

- `-waterfall`
- `-waterfall-unicode`
- `-waterfall-color`
- `-waterfall-interval-ms`
- `-waterfall-new-ms`
- `-waterfall-width`
- `-waterfall-min-db`
- `-waterfall-max-db`

By default `-waterfall-width 0` means "use terminal width", falling back to 120 columns if width cannot be detected.

## Building

The Docker image builds `freqscan` alongside `rtldavis`.

Rebuild the image:

```bash
docker compose build rtldavis
```

## Running

Run with region defaults:

```bash
docker run --rm -it \
  --name freqscan \
  --device /dev/bus/usb:/dev/bus/usb \
  --entrypoint /usr/local/bin/freqscan \
  rtldavis:latest \
  -region EU -gain 297
```

Run with the TUI waterfall:

```bash
docker run --rm -it \
  --name freqscan \
  --device /dev/bus/usb:/dev/bus/usb \
  --entrypoint /usr/local/bin/freqscan \
  rtldavis:latest \
  -region EU \
  -margin 0.5 \
  -gain 297 \
  -waterfall \
  -waterfall-unicode \
  -waterfall-color
```

Run with an explicit frequency list:

```bash
docker run --rm -it \
  --name freqscan \
  --device /dev/bus/usb:/dev/bus/usb \
  --entrypoint /usr/local/bin/freqscan \
  rtldavis:latest \
  -freqs 868.07725,868.19725,868.31725,868.43725,868.55725 \
  -gain 297
```

Run with an explicit band:

```bash
docker run --rm -it \
  --name freqscan \
  --device /dev/bus/usb:/dev/bus/usb \
  --entrypoint /usr/local/bin/freqscan \
  rtldavis:latest \
  -band-start 867800000 \
  -band-end 868800000 \
  -gain 297 \
  -waterfall \
  -waterfall-unicode \
  -waterfall-color
```

## Frequency Calibration With `freqcal`

`freqcal` is a separate tool for refining center frequencies once you already have approximate values from Gqrx or `freqscan`.

It keeps the existing decoder assumptions and sweeps a small offset range around one or more seed frequencies. The score is based on:

- CRC passes
- then total candidate packets
- then smallest absolute offset

Typical workflow:

1. Start with one seed frequency
2. Find the best small offset around it
3. Repeat for the other four channels
4. Patch those exact frequencies back into the main application

Example, one seed frequency:

```bash
docker run --rm -it \
  --name freqcal \
  --device /dev/bus/usb:/dev/bus/usb \
  --entrypoint /usr/local/bin/freqcal \
  rtldavis:latest \
  -freqs 868067000 \
  -gain 297 \
  -span-hz 20000 \
  -step-hz 1000 \
  -dwell-sec 8
```

Example, all five seeds:

```bash
docker run --rm -it \
  --name freqcal \
  --device /dev/bus/usb:/dev/bus/usb \
  --entrypoint /usr/local/bin/freqcal \
  rtldavis:latest \
  -freqs 868067000,868186000,868304000,868424000,868544000 \
  -gain 297 \
  -span-hz 20000 \
  -step-hz 1000 \
  -dwell-sec 8
```

Important flags:

- `-freqs`
- `-span-hz`
- `-step-hz`
- `-dwell-sec`
- `-gain`
- `-ppm`
- `-fc`
- `-bitrate`
- `-symbol-length`
- `-preamble`
- `-packet-symbols`

## Fixed-Frequency Capture With `freqscope`

`freqscope` is for looking at one frequency only.

It:

- tunes to a single fixed frequency
- plots amplitude over time in a TUI
- writes raw unsigned 8-bit interleaved IQ samples to a file

This is useful when you already know approximately where a pulse is and want a capture you can analyze later.

Example, one frequency:

```bash
docker run --rm -it \
  --name freqscope \
  --device /dev/bus/usb:/dev/bus/usb \
  --entrypoint /usr/local/bin/freqscope \
  rtldavis:latest \
  -freq 868067000 \
  -gain 297 \
  -sample-rate 1000000 \
  -output /tmp/capture.iq
```

Example, all five EU frequencies at once:

```bash
docker run --rm -it \
  --name freqscope \
  --device /dev/bus/usb:/dev/bus/usb \
  --entrypoint /usr/local/bin/freqscope \
  rtldavis:latest \
  -freqs 868067000,868186000,868304000,868424000,868544000 \
  -gain 297 \
  -sample-rate 1000000 \
  -output /tmp/capture.iq
```

Important flags:

- `-freq`
- `-freqs`
- `-gain`
- `-ppm`
- `-fc`
- `-sample-rate`
- `-block-bytes`
- `-update-ms`
- `-output`
- `-duration-sec`

Notes:

- the output file is raw unsigned 8-bit interleaved IQ data (`I,Q,I,Q,...`)
- when `-freqs` is used, the tool tunes to the midpoint of the requested frequencies and monitors all of them inside the captured band
- use `-duration-sec` if you want the tool to stop automatically
- use `q` to quit manually

## Main Flags

Band selection:

- `-region`
- `-freqs`
- `-margin`
- `-band-start`
- `-band-end`

Radio / FFT:

- `-sample-rate`
- `-fft-size`
- `-dwell-ms`
- `-gain`
- `-ppm`
- `-fc`
- `-device`
- `-window`

Pulse detection:

- `-fast-alpha`
- `-slow-alpha`
- `-peak-delta-db`
- `-top-per-fft`
- `-min-sep-hz`
- `-min-gap-ms`

Candidate / cycle search:

- `-initial-scan-sec`
- `-top-n`
- `-max-init-count`
- `-cycles`
- `-max-cycle-scan-sec`
- `-cycle-min-sec`
- `-cycle-max-sec`
- `-freq-gap-tol`
- `-time-gap-tol`
- `-update-sec`

Waterfall:

- `-waterfall`
- `-waterfall-width`
- `-waterfall-unicode`
- `-waterfall-color`
- `-waterfall-interval-ms`
- `-waterfall-new-ms`
- `-waterfall-min-db`
- `-waterfall-max-db`

## Region Defaults

If `-freqs` is not provided, the scanner uses the same regional frequency sets as the parser code.

- `EU`: 5 channels around 868 MHz
- `US`: 51 channels around 902-927 MHz
- `NZ`: 51 channels around 921-927 MHz

The scan band is derived from the min and max of the region set, padded by `-margin`.

## Practical Notes

- Use `-it` with Docker for the TUI and color output.
- Manual gain is usually better than AGC for this tool. `-gain 297` has been a useful starting point in this repository.
- If the RTL reports `PLL not locked!`, results may still be usable, but frequency accuracy can be worse.
- If the waterfall shows obvious pulses but the candidate list does not converge, trust the waterfall first. The detector logic is still being tuned.

## Relationship To `rtldavis`

`freqscan` is meant to help choose frequencies to test in the main receiver.

Typical workflow:

1. Use `freqscan` to inspect the band and identify likely hop frequencies.
2. Hardcode or temporarily patch those frequencies in the main parser.
3. Run `rtldavis -v -u` and check whether CRC failures improve or valid packets begin to appear.

## Files

- Scanner implementation: [cmd/freqscan/main.go](/home/leifdenby/git-repos/rtldavis/cmd/freqscan/main.go)
- Docker build: [dockerfile](/home/leifdenby/git-repos/rtldavis/dockerfile)
