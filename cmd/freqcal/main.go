package main

import (
	"flag"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	rtlsdr "github.com/jpoirier/gortlsdr"

	"github.com/leifdenby/rtldavis/crc"
	"github.com/leifdenby/rtldavis/dsp"
	"github.com/leifdenby/rtldavis/protocol"
)

type calResult struct {
	seedFreqHz   int
	testFreqHz   int
	offsetHz     int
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
		deviceIndex int
		dwellSec    int
		stepHz      int
		spanHz      int
		bitRate     int
		symbolLen   int
		preamble    string
		packetSyms  int
	)

	flag.StringVar(&freqListStr, "freqs", "", "comma-separated seed freqs (Hz or MHz); if empty, use EU defaults")
	flag.IntVar(&gain, "gain", 0, "tuner gain in tenths of dB (0 = auto)")
	flag.IntVar(&ppm, "ppm", 0, "frequency correction in ppm")
	flag.IntVar(&fc, "fc", 0, "global frequency correction in Hz")
	flag.IntVar(&deviceIndex, "device", 0, "RTL-SDR device index")
	flag.IntVar(&dwellSec, "dwell-sec", 8, "seconds to listen at each tested frequency")
	flag.IntVar(&stepHz, "step-hz", 1000, "frequency step in Hz")
	flag.IntVar(&spanHz, "span-hz", 20000, "scan +/- span in Hz around each seed frequency")
	flag.IntVar(&bitRate, "bitrate", 19200, "bitrate to use")
	flag.IntVar(&symbolLen, "symbol-length", 14, "symbol length to use")
	flag.StringVar(&preamble, "preamble", "1100101110001001", "preamble bits to search for")
	flag.IntVar(&packetSyms, "packet-symbols", 80, "packet symbols to demodulate")
	flag.Parse()

	freqs := parseFreqs(freqListStr)
	if len(freqs) == 0 {
		freqs = []float64{868067000, 868186000, 868304000, 868424000, 868544000}
	}

	if stepHz <= 0 {
		log.Fatal("step-hz must be > 0")
	}
	if spanHz < 0 {
		log.Fatal("span-hz must be >= 0")
	}

	cfg := dsp.NewPacketConfig(bitRate, symbolLen, 16, packetSyms, preamble)
	cfg.SampleRate = bitRate * symbolLen
	demod := dsp.NewDemodulator(&cfg)
	crcCalc := crc.NewCRC("CCITT-16", 0, 0x1021, 0)

	log.Printf("freqcal: bitrate=%d symbolLength=%d sampleRate=%d preamble=%s packetSymbols=%d", bitRate, symbolLen, cfg.SampleRate, preamble, packetSyms)
	log.Printf("freqcal: span=%dHz step=%dHz dwell=%ds seeds=%v", spanHz, stepHz, dwellSec, freqs)

	dev, err := rtlsdr.Open(deviceIndex)
	if err != nil {
		log.Fatalf("could not open RTL-SDR: %v", err)
	}
	defer dev.Close()

	if err := dev.SetSampleRate(cfg.SampleRate); err != nil {
		log.Fatalf("SetSampleRate failed: %v", err)
	}
	if err := dev.SetTunerGainMode(gain != 0); err != nil {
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

	allResults := make([]calResult, 0)
	bestPerSeed := make([]calResult, 0, len(freqs))
	for _, seed := range freqs {
		seedHz := int(seed)
		results := sweepSeed(dev, seedHz, fc, spanHz, stepHz, dwellSec, &cfg, demod, crcCalc)
		if len(results) == 0 {
			continue
		}
		allResults = append(allResults, results...)
		best := pickBestCal(results)
		bestPerSeed = append(bestPerSeed, best)
		log.Printf("best seed=%.0fHz -> test=%.0fHz offset=%+dHz pass=%d fail=%d total=%d",
			seed, float64(best.testFreqHz), best.offsetHz, best.crcPass, best.crcFail, best.totalPackets)
	}

	log.Printf("top results:")
	sort.Slice(allResults, func(i, j int) bool {
		if allResults[i].crcPass != allResults[j].crcPass {
			return allResults[i].crcPass > allResults[j].crcPass
		}
		if allResults[i].totalPackets != allResults[j].totalPackets {
			return allResults[i].totalPackets > allResults[j].totalPackets
		}
		return allResults[i].offsetHz < allResults[j].offsetHz
	})
	for i := 0; i < len(allResults) && i < 10; i++ {
		r := allResults[i]
		log.Printf("%d) seed=%d test=%d offset=%+dHz pass=%d fail=%d total=%d",
			i+1, r.seedFreqHz, r.testFreqHz, r.offsetHz, r.crcPass, r.crcFail, r.totalPackets)
	}

	if len(bestPerSeed) > 0 {
		log.Printf("recommended frequencies:")
		for i, r := range bestPerSeed {
			log.Printf("%d) %d", i+1, r.testFreqHz)
		}
	}
}

func sweepSeed(dev *rtlsdr.Context, seedHz, fc, spanHz, stepHz, dwellSec int, cfg *dsp.PacketConfig, demod dsp.Demodulator, crcCalc crc.CRC) []calResult {
	results := make([]calResult, 0, (2*spanHz)/stepHz+1)
	for offset := -spanHz; offset <= spanHz; offset += stepHz {
		testFreq := seedHz + offset
		res := runAtFrequency(dev, testFreq+fc, seedHz, testFreq, offset, dwellSec, cfg, demod, crcCalc)
		results = append(results, res)
		log.Printf("seed=%d test=%d offset=%+dHz pass=%d fail=%d total=%d",
			seedHz, testFreq, offset, res.crcPass, res.crcFail, res.totalPackets)
	}
	return results
}

func runAtFrequency(dev *rtlsdr.Context, tunedFreqHz, seedHz, testFreqHz, offsetHz, dwellSec int, cfg *dsp.PacketConfig, demod dsp.Demodulator, crcCalc crc.CRC) calResult {
	res := calResult{
		seedFreqHz: seedHz,
		testFreqHz: testFreqHz,
		offsetHz:   offsetHz,
	}

	if err := dev.SetCenterFreq(tunedFreqHz); err != nil {
		log.Printf("SetCenterFreq %d failed: %v", tunedFreqHz, err)
		return res
	}
	time.Sleep(100 * time.Millisecond)

	block := make([]byte, cfg.BlockSize2)
	end := time.Now().Add(time.Duration(dwellSec) * time.Second)
	for time.Now().Before(end) {
		if _, err := dev.ReadSync(block, len(block)); err != nil {
			continue
		}

		pkts := demod.Demodulate(block)
		for _, pkt := range pkts {
			for idx, b := range pkt.Data {
				pkt.Data[idx] = protocol.SwapBitOrder(b)
			}
			if len(pkt.Data) < 4 {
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

func pickBestCal(results []calResult) calResult {
	best := results[0]
	for _, r := range results[1:] {
		if r.crcPass > best.crcPass {
			best = r
			continue
		}
		if r.crcPass == best.crcPass {
			if r.totalPackets > best.totalPackets {
				best = r
				continue
			}
			if r.totalPackets == best.totalPackets && abs(r.offsetHz) < abs(best.offsetHz) {
				best = r
			}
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
		p = strings.TrimSpace(strings.ReplaceAll(p, "_", ""))
		if p == "" {
			continue
		}
		var v float64
		if _, err := fmt.Sscanf(p, "%f", &v); err != nil {
			continue
		}
		if v < 1e6 {
			v *= 1e6
		}
		out = append(out, v)
	}
	return out
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
