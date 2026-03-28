package main

import (
	"flag"
	"fmt"
	"log"
	"strings"
	"time"

	rtlsdr "github.com/jpoirier/gortlsdr"

	"github.com/leifdenby/rtldavis/crc"
	"github.com/leifdenby/rtldavis/dsp"
	"github.com/leifdenby/rtldavis/protocol"
)

type result struct {
	bitRate      int
	symbolLength int
	preamble     string
	crcPass      int
	crcFail      int
	totalPackets int
}

func main() {
	var (
		freqListStr string
		gain        int
		ppm         int
		fc          int
		sampleRate  int
		dwellSec    int
		deviceIndex int
		minSym      int
		maxSym      int
		bitRate     int
		preamble    string
	)

	flag.StringVar(&freqListStr, "freqs", "", "comma-separated freqs (Hz or MHz); if empty, use EU defaults")
	flag.IntVar(&gain, "gain", 0, "tuner gain in tenths of dB (0 = auto)")
	flag.IntVar(&ppm, "ppm", 0, "frequency correction in ppm")
	flag.IntVar(&fc, "fc", 0, "frequency correction in Hz")
	flag.IntVar(&sampleRate, "sample-rate", 268800, "sample rate in Hz")
	flag.IntVar(&dwellSec, "dwell-sec", 5, "seconds per parameter set")
	flag.IntVar(&deviceIndex, "device", 0, "RTL-SDR device index")
	flag.IntVar(&minSym, "min-sym", 12, "min symbol length to try")
	flag.IntVar(&maxSym, "max-sym", 16, "max symbol length to try")
	flag.IntVar(&bitRate, "bitrate", 19200, "bitrate to use (Hz)")
	flag.StringVar(&preamble, "preamble", "1100101110001001", "preamble bits to search for")
	flag.Parse()

	freqs := parseFreqs(freqListStr)
	if len(freqs) == 0 {
		freqs = []float64{868077250, 868197250, 868317250, 868437250, 868557250}
	}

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

	results := make([]result, 0)
	for sym := minSym; sym <= maxSym; sym++ {
		cfg := dsp.NewPacketConfig(bitRate, sym, 16, 80, preamble)
		cfg.SampleRate = sampleRate
		demod := dsp.NewDemodulator(&cfg)
		crcCalc := crc.NewCRC("CCITT-16", 0, 0x1021, 0)

		res := sweepConfig(dev, freqs, fc, &cfg, demod, crcCalc, dwellSec)
		res.bitRate = bitRate
		res.symbolLength = sym
		res.preamble = preamble
		results = append(results, res)
		log.Printf("sym=%d pass=%d fail=%d total=%d", res.symbolLength, res.crcPass, res.crcFail, res.totalPackets)
	}

	best := pickBest(results)
	log.Printf("Best: sym=%d bitrate=%d preamble=%s pass=%d fail=%d total=%d",
		best.symbolLength, best.bitRate, best.preamble, best.crcPass, best.crcFail, best.totalPackets)
}

func sweepConfig(dev *rtlsdr.Context, freqs []float64, fc int, cfg *dsp.PacketConfig, demod dsp.Demodulator, crcCalc crc.CRC, dwellSec int) result {
	res := result{}
	block := make([]byte, cfg.BlockSize2)
	end := time.Now().Add(time.Duration(dwellSec) * time.Second)
	freqIdx := 0
	lastHop := time.Now().Add(-10 * time.Second)

	for time.Now().Before(end) {
		if time.Since(lastHop) >= 2*time.Second {
			freq := int(freqs[freqIdx]) + fc
			_ = dev.SetCenterFreq(freq)
			freqIdx = (freqIdx + 1) % len(freqs)
			lastHop = time.Now()
		}

		if _, err := dev.ReadSync(block, len(block)); err != nil {
			continue
		}

		pkts := demod.Demodulate(block)
		for _, pkt := range pkts {
			for idx, b := range pkt.Data {
				pkt.Data[idx] = protocol.SwapBitOrder(b)
			}
			if len(pkt.Data) < 2 {
				continue
			}
			if crcCalc.Checksum(pkt.Data[2:]) == 0 {
				res.crcPass++
			} else {
				res.crcFail++
			}
			res.totalPackets++
		}
	}

	return res
}

func pickBest(results []result) result {
	best := result{}
	for _, r := range results {
		if r.crcPass > best.crcPass {
			best = r
		} else if r.crcPass == best.crcPass && r.totalPackets > best.totalPackets {
			best = r
		}
	}
	return best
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
