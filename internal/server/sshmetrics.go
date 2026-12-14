package server

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/sshdeploy"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/store"
)

// Server monitoring for the SSH speech service. While it runs, the launcher appends a resource
// sample to metrics.jsonl every few seconds (whole server, every GPU, and each worker process
// tree with its model). Each status poll reads the lines added since the last one and stores
// them; the console charts them per model over time.

const (
	metricsKeep     = 30 * 24 * time.Hour
	metricsChunk    = 1 << 20 // most bytes read per poll
	metricsMaxPoint = 240     // points per chart
)

type hostMetrics struct {
	CPU       *float64 `json:"cpu"`
	NCPU      int      `json:"ncpu"`
	Load1     float64  `json:"load1"`
	MemUsed   float64  `json:"mem_used"`
	MemTotal  float64  `json:"mem_total"`
	SwapUsed  float64  `json:"swap_used"`
	DiskUsed  float64  `json:"disk_used"`
	DiskTotal float64  `json:"disk_total"`
	NetRx     float64  `json:"net_rx"`
	NetTx     float64  `json:"net_tx"`
}

type gpuMetrics struct {
	Index    string   `json:"index"`
	Name     string   `json:"name"`
	Util     *float64 `json:"util"`
	MemUsed  *float64 `json:"mem_used"`
	MemTotal *float64 `json:"mem_total"`
	Temp     *float64 `json:"temp"`
	Power    *float64 `json:"power"`
}

type procMetrics struct {
	Engine  string   `json:"engine"`
	Model   string   `json:"model"`
	GPU     string   `json:"gpu"`
	PID     int      `json:"pid"`
	N       int      `json:"n"`
	RSS     float64  `json:"rss"`
	CPU     *float64 `json:"cpu"`
	GPUMem  *float64 `json:"gpu_mem"`
	GPUUtil *float64 `json:"gpu_util"`
	GPUSrc  string   `json:"gpu_src"`
}

type metricSample struct {
	T     float64                 `json:"t"`
	Run   string                  `json:"run"`
	Stage string                  `json:"stage"`
	Host  hostMetrics             `json:"host"`
	GPUs  []gpuMetrics            `json:"gpus"`
	Procs map[string]*procMetrics `json:"procs"`
}

func (p *metricSample) time() time.Time {
	sec, frac := math.Modf(p.T)
	return time.Unix(int64(sec), int64(frac*1e9))
}

// metricsCmd prints "<size> <start offset>" and then metrics.jsonl from that offset. off < 0
// (first read since the console started) starts near the end; a smaller file (rotated) starts
// over.
func metricsCmd(dir string, off int64) string {
	return "cd " + dir + " 2>/dev/null || exit 0; f=metrics.jsonl; [ -f $f ] || { echo '0 0'; exit 0; }; " +
		"sz=$(wc -c < $f); o=" + strconv.FormatInt(off, 10) + "; " +
		"if [ $o -lt 0 ]; then o=$((sz-" + strconv.Itoa(metricsChunk) + ")); [ $o -lt 0 ] && o=0; fi; " +
		"[ $sz -lt $o ] && o=0; echo \"$sz $o\"; tail -c +$((o+1)) $f | head -c " + strconv.Itoa(metricsChunk) + "; true"
}

// parseMetrics splits metricsCmd output into complete samples and the offset after them.
func parseMetrics(out string, host string) (rows []store.MetricRow, next int64, ok bool) {
	head, body, found := strings.Cut(out, "\n")
	if !found {
		head, body = out, ""
	}
	f := strings.Fields(head)
	if len(f) != 2 {
		return nil, 0, false
	}
	start, err := strconv.ParseInt(f[1], 10, 64)
	if err != nil {
		return nil, 0, false
	}
	end := strings.LastIndexByte(body, '\n')
	if end < 0 {
		return nil, start, true
	}
	for _, line := range strings.Split(body[:end], "\n") {
		var smp metricSample
		if json.Unmarshal([]byte(line), &smp) != nil || smp.T <= 0 {
			continue // a line cut in half when the first read starts mid-file
		}
		rows = append(rows, store.MetricRow{Host: host, T: smp.time(), Data: []byte(line)})
	}
	return rows, start + int64(end) + 1, true
}

// ingestMetrics reads new samples over c and stores them.
func (m *sshManager) ingestMetrics(ctx context.Context, c *sshdeploy.Conn, s *sshdeploy.Settings) {
	m.mu.Lock()
	off := m.metricsOff
	if m.metricsHost != s.Host || m.metricsDir != s.Dir {
		off = -1
	}
	m.mu.Unlock()
	out, err := c.Run(ctx, metricsCmd(sshdeploy.Quote(s.Dir), off), nil)
	if err != nil {
		return
	}
	rows, next, ok := parseMetrics(out, s.Host)
	if !ok {
		return
	}
	if err := m.srv.store.AddMetrics(rows); err != nil {
		m.srv.log.Warn("store server metrics", "err", err)
		return
	}
	m.mu.Lock()
	m.metricsOff, m.metricsHost, m.metricsDir = next, s.Host, s.Dir
	prune := time.Since(m.metricsPruned) > time.Hour
	if prune {
		m.metricsPruned = time.Now()
	}
	m.mu.Unlock()
	if prune {
		_ = m.srv.store.PruneMetrics(time.Now().Add(-metricsKeep))
	}
}

// ---- the view the console charts ----

type modelSummary struct {
	Samples    int      `json:"samples"`
	Seconds    float64  `json:"seconds"`
	First      int64    `json:"first"`
	Last       int64    `json:"last"`
	CPUAvg     *float64 `json:"cpu_avg"`
	CPUMax     *float64 `json:"cpu_max"`
	RSSAvg     *float64 `json:"rss_avg"`
	RSSMax     *float64 `json:"rss_max"`
	GPUMemAvg  *float64 `json:"gpu_mem_avg"`
	GPUMemMax  *float64 `json:"gpu_mem_max"`
	GPUUtilAvg *float64 `json:"gpu_util_avg"`
	GPUUtilMax *float64 `json:"gpu_util_max"`
}

type modelSeries struct {
	Key     string       `json:"key"`
	Role    string       `json:"role"`
	Engine  string       `json:"engine"`
	Model   string       `json:"model"`
	GPU     string       `json:"gpu"`
	CPU     []*float64   `json:"cpu"`
	RSS     []*float64   `json:"rss"`
	GPUMem  []*float64   `json:"gpu_mem"`
	GPUUtil []*float64   `json:"gpu_util"`
	Summary modelSummary `json:"summary"`
}

type gpuSeries struct {
	Index    string     `json:"index"`
	Name     string     `json:"name"`
	MemTotal float64    `json:"mem_total"`
	Util     []*float64 `json:"util"`
	Mem      []*float64 `json:"mem"`
}

type metricsView struct {
	Host     string         `json:"host"`
	From     int64          `json:"from"`
	To       int64          `json:"to"`
	Step     int64          `json:"step"`
	Latest   *metricSample  `json:"latest"`
	Live     bool           `json:"live"`
	T        []int64        `json:"t"`
	CPU      []*float64     `json:"cpu"`
	Mem      []*float64     `json:"mem"`
	Disk     []*float64     `json:"disk"`
	GPUs     []*gpuSeries   `json:"gpus"`
	Models   []*modelSeries `json:"models"`
	Samples  int            `json:"samples"`
	Interval float64        `json:"interval"`
}

// acc averages values that fall into one bucket.
type acc struct{ sum, n float64 }

func (a *acc) add(v *float64) {
	if v != nil && !math.IsNaN(*v) {
		a.sum += *v
		a.n++
	}
}

func (a acc) val() *float64 {
	if a.n == 0 {
		return nil
	}
	v := math.Round(a.sum/a.n*10) / 10
	return &v
}

// stat tracks the average and peak of one value over the whole range.
type stat struct {
	sum, n, max float64
}

func (s *stat) add(v *float64) {
	if v == nil {
		return
	}
	if s.n == 0 || *v > s.max {
		s.max = *v
	}
	s.sum += *v
	s.n++
}

func (s stat) avg() *float64 {
	if s.n == 0 {
		return nil
	}
	v := math.Round(s.sum/s.n*10) / 10
	return &v
}

func (s stat) peak() *float64 {
	if s.n == 0 {
		return nil
	}
	v := math.Round(s.max*10) / 10
	return &v
}

func pct(used, total float64) *float64 {
	if total <= 0 {
		return nil
	}
	v := used / total * 100
	return &v
}

var roleOrder = map[string]int{"asr": 0, "tts": 1, "gateway": 2}

// buildMetricsView buckets the samples of [from, to] into at most metricsMaxPoint points.
func buildMetricsView(host string, rows []store.MetricRow, latest *store.MetricRow, from, to time.Time, live bool) *metricsView {
	span := to.Sub(from).Seconds()
	step := int64(math.Max(10, math.Ceil(span/metricsMaxPoint)))
	v := &metricsView{Host: host, From: from.Unix(), To: to.Unix(), Step: step, Live: live,
		T: []int64{}, CPU: []*float64{}, Mem: []*float64{}, Disk: []*float64{}, GPUs: []*gpuSeries{}, Models: []*modelSeries{}}
	if latest != nil {
		var smp metricSample
		if json.Unmarshal(latest.Data, &smp) == nil {
			v.Latest = &smp
		}
	}

	type gpuB struct{ util, mem acc }
	type modelB struct{ cpu, rss, gmem, gutil acc }
	type bucket struct {
		cpu, mem, disk acc
		gpus           map[string]*gpuB
		models         map[string]*modelB
	}
	buckets := map[int64]*bucket{}
	gpus := map[string]*gpuSeries{}
	models := map[string]*modelSeries{}
	type mstat struct {
		cpu, rss, gmem, gutil stat
		lastT                 float64
	}
	stats := map[string]*mstat{}
	var gaps []float64
	prevT := 0.0
	for _, r := range rows {
		var smp metricSample
		if json.Unmarshal(r.Data, &smp) != nil {
			continue
		}
		v.Samples++
		if prevT > 0 {
			gaps = append(gaps, smp.T-prevT)
		}
		prevT = smp.T
		bi := (int64(smp.T) - v.From) / step
		b := buckets[bi]
		if b == nil {
			b = &bucket{gpus: map[string]*gpuB{}, models: map[string]*modelB{}}
			buckets[bi] = b
		}
		b.cpu.add(smp.Host.CPU)
		b.mem.add(pct(smp.Host.MemUsed, smp.Host.MemTotal))
		b.disk.add(pct(smp.Host.DiskUsed, smp.Host.DiskTotal))
		for _, g := range smp.GPUs {
			gs := gpus[g.Index]
			if gs == nil {
				gs = &gpuSeries{Index: g.Index}
				gpus[g.Index] = gs
			}
			gs.Name = g.Name
			if g.MemTotal != nil {
				gs.MemTotal = *g.MemTotal
			}
			gb := b.gpus[g.Index]
			if gb == nil {
				gb = &gpuB{}
				b.gpus[g.Index] = gb
			}
			gb.util.add(g.Util)
			gb.mem.add(g.MemUsed)
		}
		for role, p := range smp.Procs {
			if p == nil {
				continue
			}
			key := role + "|" + p.Engine + "|" + p.Model
			ms := models[key]
			if ms == nil {
				ms = &modelSeries{Key: key, Role: role, Engine: p.Engine, Model: p.Model}
				models[key] = ms
				stats[key] = &mstat{}
			}
			ms.GPU = p.GPU
			mb := b.models[key]
			if mb == nil {
				mb = &modelB{}
				b.models[key] = mb
			}
			rss := p.RSS
			mb.cpu.add(p.CPU)
			mb.rss.add(&rss)
			mb.gmem.add(p.GPUMem)
			mb.gutil.add(p.GPUUtil)

			st := stats[key]
			st.cpu.add(p.CPU)
			st.rss.add(&rss)
			st.gmem.add(p.GPUMem)
			st.gutil.add(p.GPUUtil)
			sum := &ms.Summary
			if sum.Samples == 0 {
				sum.First = int64(smp.T)
			}
			sum.Samples++
			sum.Last = int64(smp.T)
			if st.lastT > 0 {
				sum.Seconds += math.Min(smp.T-st.lastT, 60) // a gap longer than a minute is downtime
			}
			st.lastT = smp.T
		}
	}
	if len(gaps) > 0 {
		sort.Float64s(gaps)
		v.Interval = math.Round(gaps[len(gaps)/2]*10) / 10
	}

	idx := make([]int64, 0, len(buckets))
	for bi := range buckets {
		idx = append(idx, bi)
	}
	sort.Slice(idx, func(i, j int) bool { return idx[i] < idx[j] })
	for _, gs := range gpus {
		v.GPUs = append(v.GPUs, gs)
	}
	sort.Slice(v.GPUs, func(i, j int) bool {
		a, _ := strconv.Atoi(v.GPUs[i].Index)
		b, _ := strconv.Atoi(v.GPUs[j].Index)
		return a < b
	})
	for key, ms := range models {
		st := stats[key]
		ms.Summary.CPUAvg, ms.Summary.CPUMax = st.cpu.avg(), st.cpu.peak()
		ms.Summary.RSSAvg, ms.Summary.RSSMax = st.rss.avg(), st.rss.peak()
		ms.Summary.GPUMemAvg, ms.Summary.GPUMemMax = st.gmem.avg(), st.gmem.peak()
		ms.Summary.GPUUtilAvg, ms.Summary.GPUUtilMax = st.gutil.avg(), st.gutil.peak()
		v.Models = append(v.Models, ms)
	}
	sort.Slice(v.Models, func(i, j int) bool {
		a, b := v.Models[i], v.Models[j]
		if roleOrder[a.Role] != roleOrder[b.Role] {
			return roleOrder[a.Role] < roleOrder[b.Role]
		}
		return a.Summary.First < b.Summary.First
	})
	for _, bi := range idx {
		b := buckets[bi]
		v.T = append(v.T, v.From+bi*step+step/2)
		v.CPU = append(v.CPU, b.cpu.val())
		v.Mem = append(v.Mem, b.mem.val())
		v.Disk = append(v.Disk, b.disk.val())
		for _, gs := range v.GPUs {
			var u, m *float64
			if gb := b.gpus[gs.Index]; gb != nil {
				u, m = gb.util.val(), gb.mem.val()
			}
			gs.Util, gs.Mem = append(gs.Util, u), append(gs.Mem, m)
		}
		for _, ms := range v.Models {
			var c, r, gm, gu *float64
			if mb := b.models[ms.Key]; mb != nil {
				c, r, gm, gu = mb.cpu.val(), mb.rss.val(), mb.gmem.val(), mb.gutil.val()
			}
			ms.CPU, ms.RSS = append(ms.CPU, c), append(ms.RSS, r)
			ms.GPUMem, ms.GPUUtil = append(ms.GPUMem, gm), append(ms.GPUUtil, gu)
		}
	}
	return v
}

var metricRanges = map[string]time.Duration{
	"1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour,
}

// handleSSHMetrics serves ?range=1h|6h|24h|7d|30d (default 1h) of the configured server.
func (s *Server) handleSSHMetrics(w http.ResponseWriter, r *http.Request) {
	span, ok := metricRanges[r.URL.Query().Get("range")]
	if !ok {
		span = time.Hour
	}
	set, err := s.ssh.settings()
	if err != nil {
		storeErr(w, err)
		return
	}
	to := time.Now()
	from := to.Add(-span)
	rows, err := s.store.Metrics(set.Host, from, to)
	if err != nil {
		storeErr(w, err)
		return
	}
	latest, err := s.store.LatestMetric(set.Host)
	if err != nil {
		storeErr(w, err)
		return
	}
	st, _ := s.ssh.snapshot()
	live := st.active() && latest != nil && time.Since(latest.T) < 2*time.Minute
	writeJSON(w, http.StatusOK, buildMetricsView(set.Host, rows, latest, from, to, live))
}

func (s *Server) handleClearSSHMetrics(w http.ResponseWriter, r *http.Request) {
	set, err := s.ssh.settings()
	if err != nil {
		storeErr(w, err)
		return
	}
	if err := s.store.ClearMetrics(set.Host); err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
