package main

import (
	"fmt"
	"math"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	rtlsdr "github.com/jpoirier/gortlsdr"
)

type scanConfig struct {
	Region              string
	Freqs               []float64
	MarginPct           float64
	BandStartHz         float64
	BandEndHz           float64
	SampleRate          int
	FFTSize             int
	DwellMs             int
	MinSepHz            float64
	Gain                int
	PPM                 int
	FC                  int
	DeviceIndex         int
	CyclesNeeded        int
	UpdateSec           int
	MaxInitCount        int
	MinGapMs            int
	InitialScanSec      int
	MaxCycleScanSec     int
	CycleMinSec         int
	CycleMaxSec         int
	FreqGapTol          float64
	TimeGapTol          float64
	TopN                int
	WindowName          string
	FastAlpha           float64
	SlowAlpha           float64
	PeakDeltaDb         float64
	TopPerFFT           int
	WaterfallWidth      int
	WaterfallUnicode    bool
	WaterfallColor      bool
	WaterfallIntervalMs int
	WaterfallNewMs      int
	WaterfallScale      waterfallScale
}

type scanSnapshot struct {
	BandStart      float64
	BandEnd        float64
	BinWidth       float64
	SampleRate     int
	FFTSize        int
	Center         float64
	Phase          string
	CyclesFound    int
	CyclesNeeded   int
	InitialScanSec int
	TopN           int
	FastBins       []float64
	Selected       []candidate
	Chosen         []candidate
	RecentBins     map[int]time.Time
	PulseBins      map[int]bool
	Now            time.Time
	Status         string
}

type scanUpdateMsg struct{ snapshot scanSnapshot }
type scanDoneMsg struct {
	reason string
	final  []candidate
	err    error
}

type scanLogMsg struct {
	line string
}

type scannerModel struct {
	cfg         scanConfig
	width       int
	height      int
	scale       waterfallScale
	history     []string
	logs        []string
	snapshot    scanSnapshot
	done        *scanDoneMsg
	updates     <-chan tea.Msg
	frameStyle  lipgloss.Style
	titleStyle  lipgloss.Style
	mutedStyle  lipgloss.Style
	accentStyle lipgloss.Style
}

func runTUI(cfg scanConfig) error {
	updates := make(chan tea.Msg, 32)
	go runScannerTUI(cfg, updates)

	m := scannerModel{
		cfg:         cfg,
		updates:     updates,
		scale:       cfg.WaterfallScale,
		frameStyle:  lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("63")).Padding(0, 1),
		titleStyle:  lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("230")),
		mutedStyle:  lipgloss.NewStyle().Foreground(lipgloss.Color("245")),
		accentStyle: lipgloss.NewStyle().Foreground(lipgloss.Color("45")).Bold(true),
	}

	p := tea.NewProgram(m, tea.WithAltScreen())
	_, err := p.Run()
	return err
}

func (m scannerModel) Init() tea.Cmd {
	return waitForScanMsg(m.updates)
}

func waitForScanMsg(ch <-chan tea.Msg) tea.Cmd {
	return func() tea.Msg {
		msg, ok := <-ch
		if !ok {
			return nil
		}
		return msg
	}
}

func (m scannerModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil
	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c", "q":
			return m, tea.Quit
		case "[":
			m.scale.max -= 3
			if m.scale.max <= m.scale.min+1 {
				m.scale.max = m.scale.min + 1
			}
			m.appendLog(fmt.Sprintf("waterfall max set to %.1f dB", m.scale.max))
		case "]":
			m.scale.max += 3
			m.appendLog(fmt.Sprintf("waterfall max set to %.1f dB", m.scale.max))
		}
		m.appendFrame()
		return m, nil
	case scanUpdateMsg:
		m.snapshot = msg.snapshot
		m.appendFrame()
		return m, waitForScanMsg(m.updates)
	case scanLogMsg:
		m.appendLog(msg.line)
		return m, waitForScanMsg(m.updates)
	case scanDoneMsg:
		m.done = &msg
		return m, nil
	case nil:
		return m, nil
	default:
		return m, waitForScanMsg(m.updates)
	}
}

func (m *scannerModel) appendFrame() {
	if len(m.snapshot.FastBins) == 0 {
		return
	}
	wfWidth := m.waterfallWidth()
	highlight := candidateHighlightBins(m.snapshot.Selected, m.snapshot.Chosen, m.snapshot.BandStart, m.snapshot.BinWidth, len(m.snapshot.FastBins))
	line := renderWaterfall(
		m.snapshot.FastBins,
		wfWidth,
		m.cfg.WaterfallUnicode,
		m.cfg.WaterfallColor,
		highlight,
		m.snapshot.RecentBins,
		m.snapshot.PulseBins,
		time.Duration(m.cfg.WaterfallNewMs)*time.Millisecond,
		m.snapshot.Now,
		&m.scale,
	)
	m.history = append(m.history, line)
	maxLines := m.waterfallHeight()
	if maxLines < 1 {
		maxLines = 1
	}
	if len(m.history) > maxLines {
		m.history = m.history[len(m.history)-maxLines:]
	}
}

func (m *scannerModel) appendLog(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	m.logs = append(m.logs, line)
	maxLines := m.logHeight()
	if maxLines < 1 {
		maxLines = 1
	}
	if len(m.logs) > maxLines {
		m.logs = m.logs[len(m.logs)-maxLines:]
	}
}

func (m scannerModel) View() string {
	if m.width == 0 {
		return "starting scanner..."
	}
	status := m.renderStatusPanel()
	controls := m.renderControlsPanel()
	logPanel := m.renderLogPanel()
	waterfall := m.renderWaterfallPanel()
	body := lipgloss.JoinVertical(lipgloss.Left, status, controls, logPanel, waterfall)
	if m.done != nil {
		footer := m.frameStyle.Width(max(20, m.width-2)).Render(m.titleStyle.Render("Result") + "\n" + m.doneText())
		body = lipgloss.JoinVertical(lipgloss.Left, body, footer)
	}
	return body
}

func (m scannerModel) doneText() string {
	if m.done == nil {
		return ""
	}
	if m.done.err != nil {
		return m.done.err.Error()
	}
	parts := []string{m.done.reason}
	if len(m.done.final) > 0 {
		parts = append(parts, "")
		for i, c := range m.done.final {
			parts = append(parts, fmt.Sprintf("%d) %.1f Hz (count=%d)", i+1, c.freqHz, c.count))
		}
	}
	return strings.Join(parts, "\n")
}

func (m scannerModel) renderStatusPanel() string {
	band := fmt.Sprintf("Band %.0f-%.0f Hz | SR %d Hz | FFT %d | %.1f Hz/bin | Center %.0f Hz", m.snapshot.BandStart, m.snapshot.BandEnd, m.snapshot.SampleRate, m.snapshot.FFTSize, m.snapshot.BinWidth, m.snapshot.Center)
	phase := fmt.Sprintf("Phase %s | Cycles %d/%d | Initial scan %ds | Top %d", m.snapshot.Phase, m.snapshot.CyclesFound, m.snapshot.CyclesNeeded, m.snapshot.InitialScanSec, m.snapshot.TopN)
	selected := "Selected: " + formatCandidates(m.snapshot.Selected)
	if len(m.snapshot.Chosen) == 5 {
		selected = "Chosen: " + formatCandidates(m.snapshot.Chosen)
	}
	content := strings.Join([]string{
		m.titleStyle.Render("Scanner Status"),
		band,
		phase,
		selected,
		m.mutedStyle.Render(m.snapshot.Status),
	}, "\n")
	return m.frameStyle.Width(max(20, m.width-2)).Render(content)
}

func (m scannerModel) renderControlsPanel() string {
	scale := fmt.Sprintf("Scale %.1f to %.1f dB", m.scale.min, m.scale.max)
	content := strings.Join([]string{
		m.titleStyle.Render("Controls"),
		"q quit | [ lower max dB | ] raise max dB",
		scale,
	}, "\n")
	return m.frameStyle.Width(max(20, m.width-2)).Render(content)
}

func (m scannerModel) renderLogPanel() string {
	height := m.logHeight()
	lines := m.logs
	if len(lines) > height {
		lines = lines[len(lines)-height:]
	}
	for len(lines) < height {
		lines = append([]string{""}, lines...)
	}
	content := m.titleStyle.Render("Log") + "\n" + strings.Join(lines, "\n")
	return m.frameStyle.Width(max(20, m.width-2)).Height(height + 2).Render(content)
}

func (m scannerModel) renderWaterfallPanel() string {
	title := m.titleStyle.Render("Waterfall")
	height := m.waterfallHeight()
	if height < 1 {
		height = 1
	}
	lines := m.history
	if len(lines) > height {
		lines = lines[len(lines)-height:]
	}
	for len(lines) < height {
		lines = append([]string{""}, lines...)
	}
	content := title + "\n" + strings.Join(lines, "\n")
	return m.frameStyle.Width(max(20, m.width-2)).Height(height + 2).Render(content)
}

func (m scannerModel) waterfallWidth() int {
	w := m.width - 6
	if m.cfg.WaterfallWidth > 0 && m.cfg.WaterfallWidth < w {
		return m.cfg.WaterfallWidth
	}
	if w < 20 {
		return 20
	}
	return w
}

func (m scannerModel) waterfallHeight() int {
	h := m.height - (m.logHeight() + 15)
	if h < 6 {
		return 6
	}
	return h
}

func (m scannerModel) logHeight() int {
	if m.height >= 36 {
		return 6
	}
	return 4
}

func runScannerTUI(cfg scanConfig, out chan<- tea.Msg) {
	defer close(out)

	sendLog := func(format string, args ...any) {
		out <- scanLogMsg{line: fmt.Sprintf(format, args...)}
	}

	bandStart := cfg.BandStartHz
	bandEnd := cfg.BandEndHz
	if bandStart == 0 && bandEnd == 0 {
		bandStart, bandEnd = bandFromList(cfg.Freqs, cfg.MarginPct)
	} else if bandStart == 0 || bandEnd == 0 {
		out <- scanDoneMsg{err: fmt.Errorf("band-start and band-end must both be set if overriding")}
		return
	}
	if bandEnd <= bandStart {
		out <- scanDoneMsg{err: fmt.Errorf("invalid band: start=%f end=%f", bandStart, bandEnd)}
		return
	}

	binWidth := float64(cfg.SampleRate) / float64(cfg.FFTSize)
	centers := sweepCenters(bandStart, bandEnd, float64(cfg.SampleRate))
	sendLog("band %.0f-%.0f Hz, sample rate %d Hz, fft %d, %.1f Hz/bin", bandStart, bandEnd, cfg.SampleRate, cfg.FFTSize, binWidth)
	sendLog("window=%s fast-alpha=%.2f slow-alpha=%.2f delta=%.1f dB", cfg.WindowName, cfg.FastAlpha, cfg.SlowAlpha, cfg.PeakDeltaDb)

	dev, err := rtlsdr.Open(cfg.DeviceIndex)
	if err != nil {
		out <- scanDoneMsg{err: fmt.Errorf("could not open RTL-SDR: %w", err)}
		return
	}
	defer dev.Close()

	if err := dev.SetSampleRate(cfg.SampleRate); err != nil {
		out <- scanDoneMsg{err: fmt.Errorf("SetSampleRate failed: %w", err)}
		return
	}
	if err := dev.SetTunerGainMode(cfg.Gain != 0); err != nil {
		out <- scanDoneMsg{err: fmt.Errorf("SetTunerGainMode failed: %w", err)}
		return
	}
	if cfg.Gain != 0 {
		if err := dev.SetTunerGain(cfg.Gain); err != nil {
			out <- scanDoneMsg{err: fmt.Errorf("SetTunerGain %d failed: %w", cfg.Gain, err)}
			return
		}
		sendLog("manual gain set to %d", cfg.Gain)
	}
	if err := dev.SetFreqCorrection(cfg.PPM); err != nil {
		sendLog("ppm correction failed: %v", err)
	} else if cfg.PPM != 0 {
		sendLog("ppm correction set to %d", cfg.PPM)
	}
	if err := dev.ResetBuffer(); err != nil {
		out <- scanDoneMsg{err: fmt.Errorf("ResetBuffer failed: %w", err)}
		return
	}

	window := makeWindow(cfg.WindowName, cfg.FFTSize)
	buf := make([]uint8, cfg.FFTSize*2)
	samples := make([]complex128, cfg.FFTSize)
	binCount := int(math.Ceil((bandEnd-bandStart)/binWidth)) + 1
	fastBins := make([]float64, binCount)
	slowBins := make([]float64, binCount)
	for i := range fastBins {
		fastBins[i] = -200
		slowBins[i] = -200
	}

	cands := make(map[int]*candidate)
	recentBins := make(map[int]time.Time)
	pulseLog := make([]pulse, 0, 256)
	minGap := time.Duration(cfg.MinGapMs) * time.Millisecond
	lastWF := time.Now()
	start := time.Now()
	initialEnd := start.Add(time.Duration(cfg.InitialScanSec) * time.Second)
	phase := "initial"
	status := fmt.Sprintf("Band %.0f-%.0f Hz | Window=%s | fast=%.2f slow=%.2f | delta=%.1f dB", bandStart, bandEnd, cfg.WindowName, cfg.FastAlpha, cfg.SlowAlpha, cfg.PeakDeltaDb)

	var selected []candidate
	var chosen5 []candidate
	var cycleScanStart time.Time
	cyclesFound := 0
	lastCenter := 0.0

	for {
		for _, center := range centers {
			centerHz := int(center) + cfg.FC
			lastCenter = center
			if err := dev.SetCenterFreq(centerHz); err != nil {
				status = fmt.Sprintf("SetCenterFreq %d failed: %v", centerHz, err)
				sendLog("%s", status)
				continue
			}
			time.Sleep(50 * time.Millisecond)

			samplesPerDwell := int(float64(cfg.SampleRate) * (float64(cfg.DwellMs) / 1000.0))
			fftPerDwell := samplesPerDwell / cfg.FFTSize
			if fftPerDwell < 1 {
				fftPerDwell = 1
			}

			for i := 0; i < fftPerDwell; i++ {
				if _, err := dev.ReadSync(buf, len(buf)); err != nil {
					status = fmt.Sprintf("ReadSync failed: %v", err)
					sendLog("%s", status)
					continue
				}

				bytesToComplex(buf, samples)
				applyWindow(samples, window)
				fftInPlace(samples)
				updateAvgBins(samples, fastBins, cfg.FastAlpha, center, bandStart, bandEnd, binWidth)
				updateAvgBins(samples, slowBins, cfg.SlowAlpha, center, bandStart, bandEnd, binWidth)

				now := time.Now()
				if time.Since(lastWF) >= time.Duration(cfg.WaterfallIntervalMs)*time.Millisecond {
					lastWF = now
					deltaBins := delta(fastBins, slowBins)
					peaks := findPeaks(deltaBins, bandStart, binWidth, cfg.PeakDeltaDb, cfg.TopPerFFT)
					peaks = selectPeaks(peaks, cfg.MinSepHz, cfg.TopPerFFT)
					pulseBins := make(map[int]bool, len(peaks))
					for _, p := range peaks {
						bin := int((p.freqHz - bandStart) / binWidth)
						if bin < 0 || bin >= len(fastBins) {
							continue
						}
						pulseBins[bin] = true
						cand := cands[bin]
						if cand == nil {
							cand = &candidate{freqHz: p.freqHz}
							cands[bin] = cand
							recentBins[bin] = now
							sendLog("tracking %.1f Hz", p.freqHz)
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
						selected = filterByMaxCount(topCandidates(cands, cfg.MinSepHz, cfg.TopN), cfg.MaxInitCount)
						status = fmt.Sprintf("Initial scan running | candidates %d | max init count %d", len(selected), cfg.MaxInitCount)
					} else {
						cyclesFound = countCycles(pulseLog, chosen5, time.Duration(cfg.CycleMinSec)*time.Second, time.Duration(cfg.CycleMaxSec)*time.Second, cfg.TimeGapTol)
						status = fmt.Sprintf("Cycle detection running | cycles %d/%d", cyclesFound, cfg.CyclesNeeded)
					}

					out <- scanUpdateMsg{snapshot: scanSnapshot{
						BandStart:      bandStart,
						BandEnd:        bandEnd,
						BinWidth:       binWidth,
						SampleRate:     cfg.SampleRate,
						FFTSize:        cfg.FFTSize,
						Center:         lastCenter,
						Phase:          phase,
						CyclesFound:    cyclesFound,
						CyclesNeeded:   cfg.CyclesNeeded,
						InitialScanSec: cfg.InitialScanSec,
						TopN:           cfg.TopN,
						FastBins:       append([]float64(nil), fastBins...),
						Selected:       append([]candidate(nil), selected...),
						Chosen:         append([]candidate(nil), chosen5...),
						RecentBins:     cloneRecentBins(recentBins),
						PulseBins:      cloneBoolMap(pulseBins),
						Now:            now,
						Status:         status,
					}}
				}

				if phase == "initial" && time.Now().After(initialEnd) {
					selected = filterByMaxCount(topCandidates(cands, cfg.MinSepHz, cfg.TopN), cfg.MaxInitCount)
					chosen5 = chooseEvenlySpaced(selected, cfg.FreqGapTol)
					if len(chosen5) < 5 {
						out <- scanDoneMsg{reason: fmt.Sprintf("Could not find 5 evenly spaced freqs in top %d", cfg.TopN), final: selected}
						return
					}
					phase = "cycle"
					cycleScanStart = time.Now()
					pulseLog = pulseLog[:0]
					status = "Selected candidate set for cycle detection"
					sendLog("selected 5 candidates: %s", formatCandidates(chosen5))
				}

				if phase == "cycle" {
					if cyclesFound >= cfg.CyclesNeeded {
						out <- scanDoneMsg{reason: fmt.Sprintf("Detected %d full cycles", cyclesFound), final: chosen5}
						return
					}
					if time.Since(cycleScanStart) > time.Duration(cfg.MaxCycleScanSec)*time.Second {
						out <- scanDoneMsg{reason: fmt.Sprintf("Did not detect %d full cycles within %ds", cfg.CyclesNeeded, cfg.MaxCycleScanSec), final: selected}
						return
					}
				}
			}
		}
	}
}

func cloneRecentBins(in map[int]time.Time) map[int]time.Time {
	out := make(map[int]time.Time, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneBoolMap(in map[int]bool) map[int]bool {
	out := make(map[int]bool, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
