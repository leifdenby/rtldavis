package main

import (
	"flag"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	rtlsdr "github.com/jpoirier/gortlsdr"
)

type scopeConfig struct {
	TargetFreqs []int
	CenterFreq  int
	Gain        int
	PPM         int
	FC          int
	DeviceIndex int
	SampleRate  int
	BlockBytes  int
	UpdateMs    int
	OutputPath  string
	DurationSec int
}

type scopeSnapshot struct {
	CenterFreq   int
	TargetFreqs  []int
	SampleRate   int
	AmplitudesDb []float64
	BytesWritten int64
	StartedAt    time.Time
	Status       string
}

type scopeUpdateMsg struct{ snapshot scopeSnapshot }
type scopeDoneMsg struct {
	err error
}

type scopeModel struct {
	cfg        scopeConfig
	width      int
	height     int
	history    [][]float64
	logs       []string
	snapshot   scopeSnapshot
	updates    <-chan tea.Msg
	done       *scopeDoneMsg
	frameStyle lipgloss.Style
	titleStyle lipgloss.Style
	mutedStyle lipgloss.Style
}

func main() {
	var cfg scopeConfig
	var freqListStr string
	var singleFreq int
	flag.IntVar(&singleFreq, "freq", 0, "single target frequency in Hz")
	flag.StringVar(&freqListStr, "freqs", "", "comma-separated target frequencies in Hz or MHz")
	flag.IntVar(&cfg.Gain, "gain", 0, "tuner gain in tenths of dB (0 = auto)")
	flag.IntVar(&cfg.PPM, "ppm", 0, "frequency correction in ppm")
	flag.IntVar(&cfg.FC, "fc", 0, "extra frequency correction in Hz")
	flag.IntVar(&cfg.DeviceIndex, "device", 0, "RTL-SDR device index")
	flag.IntVar(&cfg.SampleRate, "sample-rate", 1000000, "sample rate in Hz")
	flag.IntVar(&cfg.BlockBytes, "block-bytes", 16384, "bytes to read per block")
	flag.IntVar(&cfg.UpdateMs, "update-ms", 100, "UI update interval in ms")
	flag.StringVar(&cfg.OutputPath, "output", "capture.iq", "raw unsigned 8-bit interleaved IQ output path")
	flag.IntVar(&cfg.DurationSec, "duration-sec", 0, "optional capture duration in seconds (0 = until quit)")
	flag.Parse()

	cfg.TargetFreqs = parseScopeFreqs(freqListStr)
	if len(cfg.TargetFreqs) == 0 && singleFreq > 0 {
		cfg.TargetFreqs = []int{singleFreq}
	}
	if len(cfg.TargetFreqs) == 0 {
		fmt.Fprintln(os.Stderr, "use -freq or -freqs")
		os.Exit(2)
	}
	cfg.CenterFreq = deriveCenterFreq(cfg.TargetFreqs)
	if cfg.TargetFreqs[len(cfg.TargetFreqs)-1]-cfg.TargetFreqs[0] > int(0.8*float64(cfg.SampleRate)) {
		fmt.Fprintln(os.Stderr, "target frequency span is too wide for the selected sample rate")
		os.Exit(2)
	}
	if cfg.BlockBytes <= 0 || cfg.BlockBytes%2 != 0 {
		fmt.Fprintln(os.Stderr, "-block-bytes must be a positive even number")
		os.Exit(2)
	}
	if cfg.UpdateMs <= 0 {
		fmt.Fprintln(os.Stderr, "-update-ms must be > 0")
		os.Exit(2)
	}

	if err := runScopeTUI(cfg); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runScopeTUI(cfg scopeConfig) error {
	updates := make(chan tea.Msg, 32)
	go captureScope(cfg, updates)

	m := scopeModel{
		cfg:        cfg,
		updates:    updates,
		history:    make([][]float64, len(cfg.TargetFreqs)),
		frameStyle: lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("63")).Padding(0, 1),
		titleStyle: lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("230")),
		mutedStyle: lipgloss.NewStyle().Foreground(lipgloss.Color("245")),
	}

	p := tea.NewProgram(m, tea.WithAltScreen())
	_, err := p.Run()
	return err
}

func (m scopeModel) Init() tea.Cmd {
	return waitScopeMsg(m.updates)
}

func waitScopeMsg(ch <-chan tea.Msg) tea.Cmd {
	return func() tea.Msg {
		msg, ok := <-ch
		if !ok {
			return nil
		}
		return msg
	}
}

func (m scopeModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil
	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		}
		return m, nil
	case scopeUpdateMsg:
		m.snapshot = msg.snapshot
		m.appendLog(msg.snapshot.Status)
		maxPoints := m.chartWidth() - 18
		if maxPoints < 10 {
			maxPoints = 10
		}
		if len(m.history) != len(msg.snapshot.AmplitudesDb) {
			m.history = make([][]float64, len(msg.snapshot.AmplitudesDb))
		}
		for i, amp := range msg.snapshot.AmplitudesDb {
			m.history[i] = append(m.history[i], amp)
			if len(m.history[i]) > maxPoints {
				m.history[i] = m.history[i][len(m.history[i])-maxPoints:]
			}
		}
		return m, waitScopeMsg(m.updates)
	case scopeDoneMsg:
		m.done = &msg
		if msg.err != nil {
			m.appendLog(msg.err.Error())
		} else {
			m.appendLog("capture stopped")
		}
		return m, nil
	case nil:
		return m, nil
	default:
		return m, waitScopeMsg(m.updates)
	}
}

func (m *scopeModel) appendLog(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	if len(m.logs) == 0 || m.logs[len(m.logs)-1] != line {
		m.logs = append(m.logs, line)
	}
	maxLines := m.logHeight()
	if len(m.logs) > maxLines {
		m.logs = m.logs[len(m.logs)-maxLines:]
	}
}

func (m scopeModel) View() string {
	if m.width == 0 {
		return "starting capture..."
	}
	status := m.renderStatusPanel()
	controls := m.renderControlsPanel()
	logs := m.renderLogPanel()
	chart := m.renderChartPanel()
	body := lipgloss.JoinVertical(lipgloss.Left, status, controls, logs, chart)
	if m.done != nil && m.done.err == nil {
		footer := m.frameStyle.Width(max(20, m.width-2)).Render(m.titleStyle.Render("Result") + "\nraw IQ written to " + m.cfg.OutputPath)
		body = lipgloss.JoinVertical(lipgloss.Left, body, footer)
	}
	return body
}

func (m scopeModel) renderStatusPanel() string {
	elapsed := time.Duration(0)
	if !m.snapshot.StartedAt.IsZero() {
		elapsed = time.Since(m.snapshot.StartedAt).Truncate(time.Second)
	}
	targets := make([]string, 0, len(m.snapshot.TargetFreqs))
	for _, f := range m.snapshot.TargetFreqs {
		targets = append(targets, fmt.Sprintf("%d", f))
	}
	content := strings.Join([]string{
		m.titleStyle.Render("Scope Status"),
		fmt.Sprintf("Center %d Hz | Sample rate %d Hz | Gain %d | PPM %d | FC %d", m.snapshot.CenterFreq, m.cfg.SampleRate, m.cfg.Gain, m.cfg.PPM, m.cfg.FC),
		fmt.Sprintf("Targets %s", strings.Join(targets, ", ")),
		fmt.Sprintf("Bytes written %d | Elapsed %s", m.snapshot.BytesWritten, elapsed),
		m.mutedStyle.Render("Output: " + m.cfg.OutputPath),
	}, "\n")
	return m.frameStyle.Width(max(20, m.width-2)).Render(content)
}

func (m scopeModel) renderControlsPanel() string {
	content := strings.Join([]string{
		m.titleStyle.Render("Controls"),
		"q quit",
	}, "\n")
	return m.frameStyle.Width(max(20, m.width-2)).Render(content)
}

func (m scopeModel) renderLogPanel() string {
	lines := m.logs
	for len(lines) < m.logHeight() {
		lines = append([]string{""}, lines...)
	}
	content := m.titleStyle.Render("Log") + "\n" + strings.Join(lines, "\n")
	return m.frameStyle.Width(max(20, m.width-2)).Height(m.logHeight() + 2).Render(content)
}

func (m scopeModel) renderChartPanel() string {
	height := m.chartHeight()
	width := m.chartWidth()
	content := m.titleStyle.Render("Amplitude Over Time") + "\n" + renderMultiAmplitudeCharts(m.snapshot.TargetFreqs, m.history, width, height)
	return m.frameStyle.Width(max(20, m.width-2)).Height(height + 2).Render(content)
}

func (m scopeModel) chartWidth() int {
	w := m.width - 6
	if w < 20 {
		return 20
	}
	return w
}

func (m scopeModel) chartHeight() int {
	h := m.height - 15
	if h < 8 {
		return 8
	}
	return h
}

func (m scopeModel) logHeight() int {
	if m.height >= 36 {
		return 6
	}
	return 4
}

func captureScope(cfg scopeConfig, out chan<- tea.Msg) {
	defer close(out)

	sendSnapshot := func(status string, amps []float64, bytes int64, started time.Time) {
		out <- scopeUpdateMsg{snapshot: scopeSnapshot{
			CenterFreq:   cfg.CenterFreq,
			TargetFreqs:  append([]int(nil), cfg.TargetFreqs...),
			SampleRate:   cfg.SampleRate,
			AmplitudesDb: append([]float64(nil), amps...),
			BytesWritten: bytes,
			StartedAt:    started,
			Status:       status,
		}}
	}

	f, err := os.Create(cfg.OutputPath)
	if err != nil {
		out <- scopeDoneMsg{err: fmt.Errorf("create output file: %w", err)}
		return
	}
	defer f.Close()

	dev, err := rtlsdr.Open(cfg.DeviceIndex)
	if err != nil {
		out <- scopeDoneMsg{err: fmt.Errorf("open RTL-SDR: %w", err)}
		return
	}
	defer dev.Close()

	if err := dev.SetSampleRate(cfg.SampleRate); err != nil {
		out <- scopeDoneMsg{err: fmt.Errorf("SetSampleRate failed: %w", err)}
		return
	}
	if err := dev.SetTunerGainMode(cfg.Gain != 0); err != nil {
		out <- scopeDoneMsg{err: fmt.Errorf("SetTunerGainMode failed: %w", err)}
		return
	}
	if cfg.Gain != 0 {
		if err := dev.SetTunerGain(cfg.Gain); err != nil {
			out <- scopeDoneMsg{err: fmt.Errorf("SetTunerGain failed: %w", err)}
			return
		}
	}
	if err := dev.SetFreqCorrection(cfg.PPM); err != nil {
		sendSnapshot(fmt.Sprintf("ppm correction failed: %v", err), nil, 0, time.Time{})
	}
	if err := dev.SetCenterFreq(cfg.CenterFreq + cfg.FC); err != nil {
		out <- scopeDoneMsg{err: fmt.Errorf("SetCenterFreq failed: %w", err)}
		return
	}
	if err := dev.ResetBuffer(); err != nil {
		out <- scopeDoneMsg{err: fmt.Errorf("ResetBuffer failed: %w", err)}
		return
	}

	started := time.Now()
	sendSnapshot("capture started", make([]float64, len(cfg.TargetFreqs)), 0, started)

	buf := make([]byte, cfg.BlockBytes)
	var bytesWritten int64
	lastUpdate := time.Now()
	stopAt := time.Time{}
	if cfg.DurationSec > 0 {
		stopAt = started.Add(time.Duration(cfg.DurationSec) * time.Second)
	}

	for {
		if !stopAt.IsZero() && time.Now().After(stopAt) {
			out <- scopeDoneMsg{}
			return
		}

		n, err := dev.ReadSync(buf, len(buf))
		if err != nil {
			out <- scopeDoneMsg{err: fmt.Errorf("ReadSync failed: %w", err)}
			return
		}
		if _, err := f.Write(buf[:n]); err != nil {
			out <- scopeDoneMsg{err: fmt.Errorf("write capture file: %w", err)}
			return
		}
		bytesWritten += int64(n)

		if time.Since(lastUpdate) >= time.Duration(cfg.UpdateMs)*time.Millisecond {
			lastUpdate = time.Now()
			amps := blockTargetAmplitudesDBFS(buf[:n], cfg.TargetFreqs, cfg.CenterFreq+cfg.FC, cfg.SampleRate)
			sendSnapshot(fmt.Sprintf("capturing around %d Hz", cfg.CenterFreq+cfg.FC), amps, bytesWritten, started)
		}
	}
}

func blockTargetAmplitudesDBFS(buf []byte, targets []int, centerFreq, sampleRate int) []float64 {
	out := make([]float64, len(targets))
	if len(buf) < 2 || len(targets) == 0 {
		return out
	}
	samples := len(buf) / 2
	for tIdx, target := range targets {
		freqOffset := float64(target-centerFreq) / float64(sampleRate)
		var sumRe, sumIm float64
		for i := 0; i < len(buf)-1; i += 2 {
			n := float64(i / 2)
			phase := -2 * math.Pi * freqOffset * n
			sampleRe := (float64(buf[i]) - 127.5) / 127.5
			sampleIm := (float64(buf[i+1]) - 127.5) / 127.5
			cosP := math.Cos(phase)
			sinP := math.Sin(phase)
			sumRe += sampleRe*cosP - sampleIm*sinP
			sumIm += sampleRe*sinP + sampleIm*cosP
		}
		mag := math.Sqrt(sumRe*sumRe+sumIm*sumIm) / float64(samples)
		out[tIdx] = 20 * math.Log10(mag+1e-12)
	}
	return out
}

func parseScopeFreqs(s string) []int {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]int, 0, len(parts))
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
		out = append(out, int(v))
	}
	sort.Ints(out)
	return out
}

func deriveCenterFreq(targets []int) int {
	if len(targets) == 0 {
		return 0
	}
	return (targets[0] + targets[len(targets)-1]) / 2
}

func renderMultiAmplitudeCharts(targets []int, histories [][]float64, width, height int) string {
	if len(targets) == 0 {
		return ""
	}
	perChart := height / len(targets)
	if perChart < 3 {
		perChart = 3
	}
	parts := make([]string, 0, len(targets))
	for i, f := range targets {
		h := []float64(nil)
		if i < len(histories) {
			h = histories[i]
		}
		label := fmt.Sprintf("%d Hz", f)
		chart := renderAmplitudeChart(h, width-18, perChart-1)
		lines := strings.Split(chart, "\n")
		for idx, line := range lines {
			if idx == 0 {
				lines[idx] = fmt.Sprintf("%-16s %s", label, line)
			} else {
				lines[idx] = fmt.Sprintf("%-16s %s", "", line)
			}
		}
		parts = append(parts, strings.Join(lines, "\n"))
	}
	return strings.Join(parts, "\n")
}

func renderAmplitudeChart(values []float64, width, height int) string {
	if width < 2 {
		width = 2
	}
	if height < 2 {
		height = 2
	}
	grid := make([][]rune, height)
	for r := range grid {
		grid[r] = make([]rune, width)
		for c := range grid[r] {
			grid[r][c] = ' '
		}
	}
	if len(values) == 0 {
		lines := make([]string, height)
		for i := range lines {
			lines[i] = string(grid[i])
		}
		return strings.Join(lines, "\n")
	}

	start := 0
	if len(values) > width {
		start = len(values) - width
	}
	visible := values[start:]

	minVal := visible[0]
	maxVal := visible[0]
	for _, v := range visible[1:] {
		if v < minVal {
			minVal = v
		}
		if v > maxVal {
			maxVal = v
		}
	}
	if maxVal <= minVal {
		maxVal = minVal + 1
	}

	for x, v := range visible {
		norm := (v - minVal) / (maxVal - minVal)
		y := height - 1 - int(norm*float64(height-1))
		for row := y; row < height; row++ {
			grid[row][x] = '█'
		}
	}

	lines := make([]string, height)
	for i := range lines {
		lines[i] = string(grid[i])
	}
	return strings.Join(lines, "\n")
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
