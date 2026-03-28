package main

import (
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"sort"
	"strings"
	"time"

	rtlsdr "github.com/jpoirier/gortlsdr"
)

type candidate struct {
	freqHz    float64
	count     int
	lastPulse time.Time
	totalPow  float64
	maxPow    float64
}

type pulse struct {
	freqHz float64
	time   time.Time
}

type peak struct {
	freqHz float64
	power  float64
}

type waterfallScale struct {
	min float64
	max float64
}

func main() {
	var (
		region          string
		freqListStr     string
		marginPct       float64
		bandStartHz     float64
		bandEndHz       float64
		sampleRate      int
		fftSize         int
		dwellMs         int
		minSepHz        float64
		gain            int
		ppm             int
		fc              int
		deviceIndex     int
		cyclesNeeded    int
		updateSec       int
		maxInitCount    int
		minGapMs        int
		initialScanSec  int
		maxCycleScanSec int
		cycleMinSec     int
		cycleMaxSec     int
		freqGapTol      float64
		timeGapTol      float64
		topN            int
		windowName      string
		fastAlpha       float64
		slowAlpha       float64
		peakDeltaDb     float64
		topPerFFT       int
		waterfall       bool
		wfWidth         int
		wfUnicode       bool
		wfColor         bool
		wfIntervalMs    int
		wfNewMs         int
		wfMinDb         float64
		wfMaxDb         float64
	)

	flag.StringVar(&region, "region", "EU", "frequency region: EU, US, or NZ (used if -freqs not set)")
	flag.StringVar(&freqListStr, "freqs", "", "comma-separated list of known hop freqs (Hz or MHz); if empty, uses region defaults")
	flag.Float64Var(&marginPct, "margin", 0.20, "fractional margin to extend min/max band (e.g. 0.2 = 20%)")
	flag.Float64Var(&bandStartHz, "band-start", 0, "override band start frequency in Hz (optional)")
	flag.Float64Var(&bandEndHz, "band-end", 0, "override band end frequency in Hz (optional)")
	flag.IntVar(&sampleRate, "sample-rate", 1000000, "sample rate in Hz")
	flag.IntVar(&fftSize, "fft-size", 8192, "FFT size (power of two)")
	flag.IntVar(&dwellMs, "dwell-ms", 500, "dwell time per center frequency in ms")
	flag.Float64Var(&minSepHz, "min-sep-hz", 80000, "minimum separation between detected peaks in Hz")
	flag.IntVar(&gain, "gain", 0, "tuner gain in tenths of dB (0 = auto)")
	flag.IntVar(&ppm, "ppm", 0, "frequency correction in ppm")
	flag.IntVar(&fc, "fc", 0, "frequency correction in Hz")
	flag.IntVar(&deviceIndex, "device", 0, "RTL-SDR device index")
	flag.IntVar(&cyclesNeeded, "cycles", 2, "number of full 5-frequency cycles required before exit")
	flag.IntVar(&updateSec, "update-sec", 1, "how often to log candidate frequencies (seconds)")
	flag.IntVar(&minGapMs, "min-gap-ms", 600, "minimum gap between pulses for same frequency (ms)")
	flag.IntVar(&initialScanSec, "initial-scan-sec", 20, "initial scan duration before selecting top candidates (seconds)")
	flag.IntVar(&maxCycleScanSec, "max-cycle-scan-sec", 120, "max duration to look for cycles after initial scan (seconds)")
	flag.IntVar(&cycleMinSec, "cycle-min-sec", 12, "minimum total duration of a full 5-frequency cycle (seconds)")
	flag.IntVar(&cycleMaxSec, "cycle-max-sec", 25, "maximum total duration of a full 5-frequency cycle (seconds)")
	flag.Float64Var(&freqGapTol, "freq-gap-tol", 0.15, "max relative std-dev of frequency gaps for chosen 5 (e.g. 0.15 = 15%)")
	flag.Float64Var(&timeGapTol, "time-gap-tol", 0.5, "max relative std-dev of time gaps within a cycle (e.g. 0.5 = 50%)")
	flag.IntVar(&topN, "top-n", 20, "number of top candidates to keep after initial scan")
	flag.IntVar(&maxInitCount, "max-init-count", 2, "discard candidates with more than this many pulses during initial scan")
	flag.StringVar(&windowName, "window", "blackmanharris", "window type: blackmanharris, hann, hamming, blackman, rect")
	flag.Float64Var(&fastAlpha, "fast-alpha", 0.4, "EMA alpha for fast spectrum (0-1)")
	flag.Float64Var(&slowAlpha, "slow-alpha", 0.02, "EMA alpha for slow spectrum (0-1)")
	flag.Float64Var(&peakDeltaDb, "peak-delta-db", 6, "min dB above slow baseline to count as a peak")
	flag.IntVar(&topPerFFT, "top-per-fft", 10, "max peaks per FFT to consider after thresholding")
	flag.BoolVar(&waterfall, "waterfall", false, "render ASCII waterfall line each update")
	flag.IntVar(&wfWidth, "waterfall-width", 0, "waterfall width in characters (0 = auto)")
	flag.BoolVar(&wfUnicode, "waterfall-unicode", false, "use unicode grayscale characters for waterfall")
	flag.BoolVar(&wfColor, "waterfall-color", false, "use ANSI color for waterfall")
	flag.IntVar(&wfIntervalMs, "waterfall-interval-ms", 100, "waterfall update interval in ms")
	flag.IntVar(&wfNewMs, "waterfall-new-ms", 1500, "highlight newly added candidate bins for this many ms")
	flag.Float64Var(&wfMinDb, "waterfall-min-db", 0, "fixed waterfall minimum dB (0 = auto)")
	flag.Float64Var(&wfMaxDb, "waterfall-max-db", 0, "fixed waterfall maximum dB (0 = auto)")
	flag.Parse()

	if wfWidth <= 0 {
		wfWidth = detectTerminalWidth(120)
	}

	freqs := parseFreqs(freqListStr)
	if len(freqs) == 0 {
		freqs = defaultRegionFreqs(region)
		if len(freqs) == 0 {
			log.Fatalf("unknown region %q (use EU, US, or NZ)", region)
		}
	}

	if !isPowerOfTwo(fftSize) {
		log.Fatalf("fft-size must be power of two, got %d", fftSize)
	}

	if waterfall {
		cfg := scanConfig{
			Region:              region,
			Freqs:               freqs,
			MarginPct:           marginPct,
			BandStartHz:         bandStartHz,
			BandEndHz:           bandEndHz,
			SampleRate:          sampleRate,
			FFTSize:             fftSize,
			DwellMs:             dwellMs,
			MinSepHz:            minSepHz,
			Gain:                gain,
			PPM:                 ppm,
			FC:                  fc,
			DeviceIndex:         deviceIndex,
			CyclesNeeded:        cyclesNeeded,
			UpdateSec:           updateSec,
			MaxInitCount:        maxInitCount,
			MinGapMs:            minGapMs,
			InitialScanSec:      initialScanSec,
			MaxCycleScanSec:     maxCycleScanSec,
			CycleMinSec:         cycleMinSec,
			CycleMaxSec:         cycleMaxSec,
			FreqGapTol:          freqGapTol,
			TimeGapTol:          timeGapTol,
			TopN:                topN,
			WindowName:          windowName,
			FastAlpha:           fastAlpha,
			SlowAlpha:           slowAlpha,
			PeakDeltaDb:         peakDeltaDb,
			TopPerFFT:           topPerFFT,
			WaterfallWidth:      wfWidth,
			WaterfallUnicode:    wfUnicode,
			WaterfallColor:      wfColor,
			WaterfallIntervalMs: wfIntervalMs,
			WaterfallNewMs:      wfNewMs,
			WaterfallScale: waterfallScale{
				min: wfMinDb,
				max: wfMaxDb,
			},
		}
		if err := runTUI(cfg); err != nil {
			log.Fatal(err)
		}
		return
	}

	bandStart := bandStartHz
	bandEnd := bandEndHz
	if bandStart == 0 && bandEnd == 0 {
		bandStart, bandEnd = bandFromList(freqs, marginPct)
	} else if bandStart == 0 || bandEnd == 0 {
		log.Fatalf("band-start and band-end must both be set if overriding")
	}
	if bandEnd <= bandStart {
		log.Fatalf("invalid band: start=%f end=%f", bandStart, bandEnd)
	}

	binWidth := float64(sampleRate) / float64(fftSize)
	centers := sweepCenters(bandStart, bandEnd, float64(sampleRate))
	log.Printf("Band: %.0f - %.0f Hz (span %.0f Hz, margin %.0f%%)", bandStart, bandEnd, bandEnd-bandStart, marginPct*100)
	log.Printf("Sample rate: %d Hz, FFT size: %d (bin %.1f Hz)", sampleRate, fftSize, binWidth)
	log.Printf("Sweep centers (%d): %v", len(centers), centers)
	log.Printf("Initial scan: %ds, then top %d candidates, then %d cycles", initialScanSec, topN, cyclesNeeded)
	log.Printf("Window=%s fast-alpha=%.2f slow-alpha=%.2f peak-delta-db=%.1f", windowName, fastAlpha, slowAlpha, peakDeltaDb)

	dev, err := rtlsdr.Open(deviceIndex)
	if err != nil {
		log.Fatalf("could not open RTL-SDR: %v", err)
	}
	defer dev.Close()

	if err := dev.SetSampleRate(sampleRate); err != nil {
		log.Fatalf("SetSampleRate failed: %v", err)
	}

	manualGain := gain != 0
	if err := dev.SetTunerGainMode(manualGain); err != nil {
		log.Fatalf("SetTunerGainMode failed: %v", err)
	}
	if gain != 0 {
		if err := dev.SetTunerGain(gain); err != nil {
			log.Printf("SetTunerGain %d failed: %v", gain, err)
		}
	}

	if err := dev.SetFreqCorrection(ppm); err != nil {
		log.Printf("SetFreqCorrection %d ppm failed: %v", ppm, err)
	}

	if err := dev.ResetBuffer(); err != nil {
		log.Fatalf("ResetBuffer failed: %v", err)
	}

	window := makeWindow(windowName, fftSize)
	buf := make([]uint8, fftSize*2)
	samples := make([]complex128, fftSize)
	binCount := int(math.Ceil((bandEnd-bandStart)/binWidth)) + 1
	fastBins := make([]float64, binCount)
	slowBins := make([]float64, binCount)
	for i := range fastBins {
		fastBins[i] = -200
		slowBins[i] = -200
	}

	cands := make(map[int]*candidate)
	pulseLog := make([]pulse, 0, 256)
	minGap := time.Duration(minGapMs) * time.Millisecond

	lastUpdate := time.Now()
	start := time.Now()
	initialEnd := start.Add(time.Duration(initialScanSec) * time.Second)
	phase := "initial"

	var selected []candidate
	var chosen5 []candidate
	cycleScanStart := time.Time{}
	cyclesFound := 0

	for {
		for _, center := range centers {
			centerHz := int(center) + fc
			if err := dev.SetCenterFreq(centerHz); err != nil {
				log.Printf("SetCenterFreq %d failed: %v", centerHz, err)
				continue
			}
			time.Sleep(50 * time.Millisecond)

			samplesPerDwell := int(float64(sampleRate) * (float64(dwellMs) / 1000.0))
			fftPerDwell := samplesPerDwell / fftSize
			if fftPerDwell < 1 {
				fftPerDwell = 1
			}

			for i := 0; i < fftPerDwell; i++ {
				if _, err := dev.ReadSync(buf, len(buf)); err != nil {
					log.Printf("ReadSync failed: %v", err)
					continue
				}

				bytesToComplex(buf, samples)
				applyWindow(samples, window)
				fftInPlace(samples)
				updateAvgBins(samples, fastBins, fastAlpha, center, bandStart, bandEnd, binWidth)
				updateAvgBins(samples, slowBins, slowAlpha, center, bandStart, bandEnd, binWidth)

				if time.Since(lastUpdate) >= time.Duration(updateSec)*time.Second {
					lastUpdate = time.Now()
					deltaBins := delta(fastBins, slowBins)
					peaks := findPeaks(deltaBins, bandStart, binWidth, peakDeltaDb, topPerFFT)
					peaks = selectPeaks(peaks, minSepHz, topPerFFT)
					now := time.Now()
					for _, p := range peaks {
						bin := int((p.freqHz - bandStart) / binWidth)
						if bin < 0 || bin >= len(fastBins) {
							continue
						}
						cand := cands[bin]
						if cand == nil {
							cand = &candidate{freqHz: p.freqHz}
							cands[bin] = cand
						}
						cand.totalPow += p.power
						if p.power > cand.maxPow {
							cand.maxPow = p.power
						}
						if cand.lastPulse.IsZero() || now.Sub(cand.lastPulse) >= minGap {
							cand.count++
							cand.lastPulse = now
							if phase == "cycle" && isSelectedFreq(selected, cand.freqHz) {
								pulseLog = append(pulseLog, pulse{freqHz: cand.freqHz, time: now})
							}
						}
					}

					if phase == "initial" {
						top := topCandidates(cands, minSepHz, topN)
						top = filterByMaxCount(top, maxInitCount)
						log.Printf("Candidates (top %d): %s", topN, formatCandidates(top))
					} else {
						log.Printf("Candidates (top %d): %s", topN, formatCandidates(selected))
						if len(chosen5) == 5 {
							cyclesFound = countCycles(pulseLog, chosen5, time.Duration(cycleMinSec)*time.Second, time.Duration(cycleMaxSec)*time.Second, timeGapTol)
							log.Printf("Cycles detected: %d/%d", cyclesFound, cyclesNeeded)
						}
					}
				}

				if phase == "initial" && time.Now().After(initialEnd) {
					selected = topCandidates(cands, minSepHz, topN)
					selected = filterByMaxCount(selected, maxInitCount)
					chosen5 = chooseEvenlySpaced(selected, freqGapTol)
					if len(chosen5) < 5 {
						log.Printf("Could not find 5 evenly spaced freqs in top %d; stopping.", topN)
						reportFinal(selected)
						return
					}
					log.Printf("Selected top %d candidates.", topN)
					log.Printf("Chosen 5 (freq spacing): %s", formatCandidates(chosen5))
					phase = "cycle"
					cycleScanStart = time.Now()
					pulseLog = pulseLog[:0]
				}

				if phase == "cycle" {
					if cyclesFound >= cyclesNeeded {
						log.Printf("Detected %d full cycles; done.", cyclesFound)
						reportFinal(chosen5)
						return
					}
					if time.Since(cycleScanStart) > time.Duration(maxCycleScanSec)*time.Second {
						log.Printf("Did not detect %d full cycles within %ds; giving up.", cyclesNeeded, maxCycleScanSec)
						reportFinal(selected)
						return
					}
				}
			}
		}
	}
}

func parseFreqs(s string) []float64 {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]float64, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		var v float64
		_, err := fmt.Sscanf(p, "%f", &v)
		if err != nil {
			continue
		}
		if v < 1e6 {
			v = v * 1e6
		}
		out = append(out, v)
	}
	return out
}

func defaultRegionFreqs(region string) []float64 {
	switch strings.ToUpper(strings.TrimSpace(region)) {
	case "EU":
		return []float64{
			868077250, 868197250, 868317250, 868437250, 868557250,
		}
	case "US":
		return []float64{
			902419338, 902921088, 903422839, 903924589, 904426340, 904928090,
			905429841, 905931591, 906433342, 906935092, 907436843, 907938593,
			908440344, 908942094, 909443845, 909945595, 910447346, 910949096,
			911450847, 911952597, 912454348, 912956099, 913457849, 913959599,
			914461350, 914963100, 915464850, 915966601, 916468351, 916970102,
			917471852, 917973603, 918475353, 918977104, 919478854, 919980605,
			920482355, 920984106, 921485856, 921987607, 922489357, 922991108,
			923492858, 923994609, 924496359, 924998110, 925499860, 926001611,
			926503361, 927005112, 927506862,
		}
	case "NZ":
		return []float64{
			921070709, 921207977, 921345642, 921482910, 921620178, 921757446,
			921894714, 922031586, 922168854, 922306519, 922443787, 922581055,
			922718323, 922855591, 922992859, 923130127, 923267395, 923404266,
			923541931, 923678802, 923816467, 923953735, 924091003, 924228271,
			924365143, 924502411, 924638885, 924776550, 924913818, 925051086,
			925188354, 925325623, 925462494, 925600159, 925737030, 925874695,
			926011963, 926149231, 926286499, 926423370, 926561035, 926697906,
			926835571, 926972839, 927110107, 927246979, 927384644, 927521515,
			927658783, 927796448, 927933716,
		}
	default:
		return nil
	}
}

func bandFromList(freqs []float64, marginPct float64) (float64, float64) {
	minF, maxF := freqs[0], freqs[0]
	for _, f := range freqs[1:] {
		if f < minF {
			minF = f
		}
		if f > maxF {
			maxF = f
		}
	}
	span := maxF - minF
	if span <= 0 {
		span = maxF * 0.01
	}
	margin := span * marginPct
	return minF - margin, maxF + margin
}

func sweepCenters(start, end, sampleRate float64) []float64 {
	span := end - start
	if span <= sampleRate {
		return []float64{(start + end) / 2}
	}

	step := sampleRate * 0.8
	centers := []float64{}
	for center := start + sampleRate/2; center <= end-sampleRate/2; center += step {
		centers = append(centers, center)
	}
	if len(centers) == 0 {
		centers = append(centers, (start+end)/2)
	}
	return centers
}

func bytesToComplex(in []uint8, out []complex128) {
	for i := 0; i < len(out); i++ {
		re := (float64(in[2*i]) - 127.4) / 127.6
		im := (float64(in[2*i+1]) - 127.4) / 127.6
		out[i] = complex(re, im)
	}
}

func makeWindow(name string, n int) []float64 {
	w := make([]float64, n)
	name = strings.ToLower(strings.TrimSpace(name))
	switch name {
	case "hann":
		for i := 0; i < n; i++ {
			w[i] = 0.5 * (1 - math.Cos(2*math.Pi*float64(i)/float64(n-1)))
		}
	case "hamming":
		for i := 0; i < n; i++ {
			w[i] = 0.54 - 0.46*math.Cos(2*math.Pi*float64(i)/float64(n-1))
		}
	case "blackman":
		for i := 0; i < n; i++ {
			a0 := 0.42
			a1 := 0.5
			a2 := 0.08
			p := 2 * math.Pi * float64(i) / float64(n-1)
			w[i] = a0 - a1*math.Cos(p) + a2*math.Cos(2*p)
		}
	case "rect":
		for i := 0; i < n; i++ {
			w[i] = 1.0
		}
	default: // blackmanharris
		for i := 0; i < n; i++ {
			a0 := 0.35875
			a1 := 0.48829
			a2 := 0.14128
			a3 := 0.01168
			p := 2 * math.Pi * float64(i) / float64(n-1)
			w[i] = a0 - a1*math.Cos(p) + a2*math.Cos(2*p) - a3*math.Cos(3*p)
		}
	}
	return w
}

func applyWindow(samples []complex128, window []float64) {
	for i := range samples {
		samples[i] *= complex(window[i], 0)
	}
}

func fftInPlace(a []complex128) {
	n := len(a)
	j := 0
	for i := 1; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j &= ^bit
		}
		j |= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}

	for length := 2; length <= n; length <<= 1 {
		ang := -2 * math.Pi / float64(length)
		wlen := complex(math.Cos(ang), math.Sin(ang))
		for i := 0; i < n; i += length {
			w := complex(1, 0)
			for j := 0; j < length/2; j++ {
				u := a[i+j]
				v := a[i+j+length/2] * w
				a[i+j] = u + v
				a[i+j+length/2] = u - v
				w *= wlen
			}
		}
	}
}

func updateAvgBins(fft []complex128, avg []float64, alpha float64, center, bandStart, bandEnd, binWidth float64) {
	if alpha <= 0 {
		alpha = 0.01
	}
	if alpha > 1 {
		alpha = 1
	}
	n := len(fft)
	half := n / 2
	for i := 0; i < n; i++ {
		idx := (i + half) % n
		v := fft[idx]
		power := real(v)*real(v) + imag(v)*imag(v)
		db := 10 * math.Log10(power+1e-12)
		freqOffset := (float64(i) - float64(half)) * binWidth
		absFreq := center + freqOffset
		if absFreq < bandStart || absFreq > bandEnd {
			continue
		}
		bin := int((absFreq - bandStart) / binWidth)
		if bin < 0 || bin >= len(avg) {
			continue
		}
		avg[bin] = (1-alpha)*avg[bin] + alpha*db
	}
}

func findPeaks(deltaBins []float64, bandStart, binWidth, deltaDb float64, maxPeaks int) []peak {
	if len(deltaBins) < 3 {
		return nil
	}

	noise := median(deltaBins)
	threshold := noise + deltaDb
	peaks := make([]peak, 0, maxPeaks)

	for i := 1; i < len(deltaBins)-1; i++ {
		if deltaBins[i] > deltaBins[i-1] && deltaBins[i] > deltaBins[i+1] && deltaBins[i] >= threshold {
			peaks = append(peaks, peak{
				freqHz: bandStart + float64(i)*binWidth,
				power:  deltaBins[i],
			})
		}
	}

	sort.Slice(peaks, func(i, j int) bool { return peaks[i].power > peaks[j].power })
	if len(peaks) > maxPeaks {
		peaks = peaks[:maxPeaks]
	}
	return peaks
}

func delta(fast, slow []float64) []float64 {
	n := len(fast)
	if len(slow) < n {
		n = len(slow)
	}
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		out[i] = fast[i] - slow[i]
	}
	return out
}

func selectPeaks(peaks []peak, minSepHz float64, maxPeaks int) []peak {
	if len(peaks) == 0 {
		return nil
	}
	sort.Slice(peaks, func(i, j int) bool { return peaks[i].power > peaks[j].power })
	selected := make([]peak, 0, maxPeaks)
	for _, p := range peaks {
		ok := true
		for _, s := range selected {
			if math.Abs(p.freqHz-s.freqHz) < minSepHz {
				ok = false
				break
			}
		}
		if ok {
			selected = append(selected, p)
			if len(selected) >= maxPeaks {
				break
			}
		}
	}
	return selected
}

func topCandidates(cands map[int]*candidate, minSepHz float64, maxPeaks int) []candidate {
	list := make([]candidate, 0, len(cands))
	for _, c := range cands {
		list = append(list, *c)
	}

	sort.Slice(list, func(i, j int) bool {
		if list[i].maxPow == list[j].maxPow {
			return list[i].totalPow > list[j].totalPow
		}
		return list[i].maxPow > list[j].maxPow
	})

	selected := make([]candidate, 0, maxPeaks)
	for _, c := range list {
		ok := true
		for _, s := range selected {
			if math.Abs(c.freqHz-s.freqHz) < minSepHz {
				ok = false
				break
			}
		}
		if ok {
			selected = append(selected, c)
			if len(selected) >= maxPeaks {
				break
			}
		}
	}

	sort.Slice(selected, func(i, j int) bool { return selected[i].freqHz < selected[j].freqHz })
	return selected
}

func chooseEvenlySpaced(cands []candidate, tol float64) []candidate {
	if len(cands) < 5 {
		return nil
	}
	best := []candidate{}
	bestScore := math.MaxFloat64

	for a := 0; a < len(cands)-4; a++ {
		for b := a + 1; b < len(cands)-3; b++ {
			for c := b + 1; c < len(cands)-2; c++ {
				for d := c + 1; d < len(cands)-1; d++ {
					for e := d + 1; e < len(cands); e++ {
						combo := []candidate{cands[a], cands[b], cands[c], cands[d], cands[e]}
						sort.Slice(combo, func(i, j int) bool { return combo[i].freqHz < combo[j].freqHz })
						gaps := []float64{
							combo[1].freqHz - combo[0].freqHz,
							combo[2].freqHz - combo[1].freqHz,
							combo[3].freqHz - combo[2].freqHz,
							combo[4].freqHz - combo[3].freqHz,
						}
						mean, std := meanStd(gaps)
						if mean <= 0 {
							continue
						}
						rel := std / mean
						if rel <= tol && rel < bestScore {
							bestScore = rel
							best = combo
						}
					}
				}
			}
		}
	}

	return best
}

func formatCandidates(cands []candidate) string {
	parts := make([]string, 0, len(cands))
	for _, c := range cands {
		parts = append(parts, fmt.Sprintf("%.1fHz (count=%d)", c.freqHz, c.count))
	}
	return strings.Join(parts, ", ")
}

func filterByMaxCount(cands []candidate, maxCount int) []candidate {
	if maxCount <= 0 {
		return cands
	}
	out := make([]candidate, 0, len(cands))
	for _, c := range cands {
		if c.count <= maxCount {
			out = append(out, c)
		}
	}
	return out
}

func isSelectedFreq(selected []candidate, freqHz float64) bool {
	for _, s := range selected {
		if math.Abs(s.freqHz-freqHz) < 1.0 {
			return true
		}
	}
	return false
}

func countCycles(pulses []pulse, chosen []candidate, minDur, maxDur time.Duration, gapTol float64) int {
	if len(chosen) < 5 || len(pulses) == 0 {
		return 0
	}

	allowed := make(map[int]bool)
	for _, c := range chosen {
		allowed[int(math.Round(c.freqHz))] = true
	}

	filtered := make([]pulse, 0, len(pulses))
	for _, p := range pulses {
		if allowed[int(math.Round(p.freqHz))] {
			filtered = append(filtered, p)
		}
	}
	if len(filtered) == 0 {
		return 0
	}

	cycles := 0
	startIdx := 0
	for startIdx < len(filtered) {
		startTime := filtered[startIdx].time
		seen := make(map[int]time.Time)
		endIdx := startIdx
		for endIdx < len(filtered) {
			if filtered[endIdx].time.Sub(startTime) > maxDur {
				break
			}
			f := int(math.Round(filtered[endIdx].freqHz))
			if _, ok := seen[f]; !ok {
				seen[f] = filtered[endIdx].time
			}
			endIdx++
			if len(seen) == 5 {
				// Evaluate time gaps.
				times := make([]time.Time, 0, 5)
				for _, t := range seen {
					times = append(times, t)
				}
				sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })
				dur := times[len(times)-1].Sub(times[0])
				if dur < minDur || dur > maxDur {
					break
				}
				gaps := make([]float64, 0, 4)
				for i := 1; i < len(times); i++ {
					gaps = append(gaps, times[i].Sub(times[i-1]).Seconds())
				}
				mean, std := meanStd(gaps)
				if mean > 0 && (std/mean) <= gapTol {
					cycles++
				}
				break
			}
		}
		startIdx = endIdx
	}
	return cycles
}

func reportFinal(top []candidate) {
	log.Printf("Final candidates:")
	for i, c := range top {
		log.Printf("%d) freq=%.1f Hz count=%d", i+1, c.freqHz, c.count)
	}
}

func median(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	cpy := make([]float64, len(vals))
	copy(cpy, vals)
	sort.Float64s(cpy)
	mid := len(cpy) / 2
	if len(cpy)%2 == 0 {
		return (cpy[mid-1] + cpy[mid]) / 2
	}
	return cpy[mid]
}

func meanStd(vals []float64) (float64, float64) {
	if len(vals) == 0 {
		return 0, 0
	}
	var sum float64
	for _, v := range vals {
		sum += v
	}
	mean := sum / float64(len(vals))
	var varSum float64
	for _, v := range vals {
		d := v - mean
		varSum += d * d
	}
	std := math.Sqrt(varSum / float64(len(vals)))
	return mean, std
}

func isPowerOfTwo(n int) bool {
	return n > 0 && (n&(n-1)) == 0
}

func detectTerminalWidth(def int) int {
	if def <= 0 {
		def = 120
	}
	if val := getenv("COLUMNS"); val != "" {
		var w int
		if _, err := fmt.Sscanf(val, "%d", &w); err == nil && w > 20 {
			return w
		}
	}
	return def
}

func getenv(key string) string {
	return strings.TrimSpace(os.Getenv(key))
}

func renderWaterfall(avgBins []float64, width int, unicode, color bool, peakBins map[int]bool, recentBins map[int]time.Time, pulseBins map[int]bool, recentFor time.Duration, now time.Time, scale *waterfallScale) string {
	if width <= 0 {
		width = 80
	}
	if len(avgBins) == 0 {
		return ""
	}

	minVal, maxVal := scaleBounds(avgBins, scale)

	chars := []rune(" .:-=+*#%@")
	if unicode {
		chars = []rune(" ▁▂▃▄▅▆▇█")
	}
	binPerCol := float64(len(avgBins)) / float64(width)
	out := make([]rune, 0, width)

	for i := 0; i < width; i++ {
		start := int(math.Floor(float64(i) * binPerCol))
		end := int(math.Floor(float64(i+1) * binPerCol))
		if end <= start {
			end = start + 1
		}
		if end > len(avgBins) {
			end = len(avgBins)
		}

		var sum float64
		for j := start; j < end; j++ {
			sum += avgBins[j]
		}
		avg := sum / float64(end-start)
		norm := (avg - minVal) / (maxVal - minVal)
		if norm < 0 {
			norm = 0
		} else if norm > 1 {
			norm = 1
		}
		idx := int(norm * float64(len(chars)-1))
		if color {
			out = append(out, colorize(chars[idx], norm, peakBins, recentBins, pulseBins, recentFor, now, start, end)...)
		} else {
			out = append(out, chars[idx])
		}
	}

	return string(out)
}

func scaleBounds(avgBins []float64, scale *waterfallScale) (float64, float64) {
	if scale == nil {
		minVal := percentile(avgBins, 0.05)
		maxVal := percentile(avgBins, 0.95)
		if maxVal <= minVal {
			maxVal = minVal + 1
		}
		return minVal, maxVal
	}

	if scale.max <= scale.min {
		scale.min = percentile(avgBins, 0.05)
		scale.max = percentile(avgBins, 0.95)
		if scale.max <= scale.min {
			scale.max = scale.min + 1
		}
	}
	return scale.min, scale.max
}

func colorize(ch rune, norm float64, peakBins map[int]bool, recentBins map[int]time.Time, pulseBins map[int]bool, recentFor time.Duration, now time.Time, start, end int) []rune {
	if norm < 0 {
		norm = 0
	} else if norm > 1 {
		norm = 1
	}
	shade := int(232 + norm*23)
	colorCode := shade
	if isRecentRange(recentBins, recentFor, now, start, end) {
		colorCode = 226
	} else if isPulseRange(pulseBins, start, end) {
		colorCode = 27
	} else if isPeakRange(peakBins, start, end) {
		colorCode = 196
	}
	seq := fmt.Sprintf("\x1b[38;5;%dm", colorCode)
	reset := "\x1b[0m"
	r := []rune(seq)
	r = append(r, ch)
	r = append(r, []rune(reset)...)
	return r
}

func isPeakRange(peakBins map[int]bool, start, end int) bool {
	if len(peakBins) == 0 {
		return false
	}
	for i := start; i < end; i++ {
		if peakBins[i] {
			return true
		}
	}
	return false
}

func isRecentRange(recentBins map[int]time.Time, recentFor time.Duration, now time.Time, start, end int) bool {
	if len(recentBins) == 0 {
		return false
	}
	for i := start; i < end; i++ {
		if t, ok := recentBins[i]; ok {
			if now.Sub(t) <= recentFor {
				return true
			}
		}
	}
	return false
}

func isPulseRange(pulseBins map[int]bool, start, end int) bool {
	if len(pulseBins) == 0 {
		return false
	}
	for i := start; i < end; i++ {
		if pulseBins[i] {
			return true
		}
	}
	return false
}

func candidateHighlightBins(selected, chosen []candidate, bandStart, binWidth float64, binCount int) map[int]bool {
	highlight := make(map[int]bool)
	var src []candidate
	if len(chosen) == 5 {
		src = chosen
	} else {
		src = selected
	}
	for _, c := range src {
		bin := int((c.freqHz - bandStart) / binWidth)
		for i := bin - 1; i <= bin+1; i++ {
			if i >= 0 && i < binCount {
				highlight[i] = true
			}
		}
	}
	return highlight
}

func percentile(vals []float64, p float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	if p <= 0 {
		return vals[0]
	}
	if p >= 1 {
		return vals[len(vals)-1]
	}
	cp := make([]float64, len(vals))
	copy(cp, vals)
	sort.Float64s(cp)
	pos := p * float64(len(cp)-1)
	i := int(math.Floor(pos))
	f := pos - float64(i)
	if i+1 < len(cp) {
		return cp[i] + f*(cp[i+1]-cp[i])
	}
	return cp[i]
}
