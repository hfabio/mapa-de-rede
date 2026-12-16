package main

// Histórico em disco (pasta historico/, um JSON por linha):
//   ping-minutos.jsonl  - resumo de cada minuto do ping contínuo, por rota
//   traceroutes.jsonl   - resumo de cada traceroute (manual ou automático)
// Guarda os últimos 30 dias.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"
)

const (
	historyDir  = "historico"
	keepHistory = 30 * 24 * time.Hour
)

type Minute struct {
	Key    string   `json:"key"`
	T      int64    `json:"t"` // início do minuto, unix ms
	Sent   int      `json:"sent"`
	Recv   int      `json:"recv"`
	Min    *float64 `json:"min,omitempty"`
	Avg    *float64 `json:"avg,omitempty"`
	Max    *float64 `json:"max,omitempty"`
	Jitter *float64 `json:"jitter,omitempty"`
}

type TraceSummary struct {
	T         int64    `json:"t"`
	Key       string   `json:"key"`
	Name      string   `json:"name"`
	Host      string   `json:"host"`
	DestIP    string   `json:"dest_ip"`
	Auto      bool     `json:"auto"`
	RTT       *float64 `json:"rtt"`
	Loss      *float64 `json:"loss"`
	Jitter    *float64 `json:"jitter"`
	Hops      int      `json:"hops"`
	Reached   bool     `json:"reached"`
	PathKm    int      `json:"path_km"`
	ASPath    []string `json:"as_path"`
	Countries []string `json:"countries"`
	WorstHop  *Jump    `json:"worst_jump"`
	Error     string   `json:"error,omitempty"`
}

type History struct {
	mu      sync.Mutex
	minutes []Minute
	traces  []TraceSummary
	last    map[string]Result // último traceroute completo de cada rota (só memória)
}

var history = &History{last: map[string]Result{}}

func readJSONL[T any](name string) []T {
	var out []T
	f, err := os.Open(filepath.Join(historyDir, name))
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var v T
		if json.Unmarshal(sc.Bytes(), &v) == nil {
			out = append(out, v)
		}
	}
	return out
}

func appendJSONL(name string, v any) {
	_ = os.MkdirAll(historyDir, 0o755)
	f, err := os.OpenFile(filepath.Join(historyDir, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		log.Printf("[historico] %v", err)
		return
	}
	defer f.Close()
	b, _ := json.Marshal(v)
	_, _ = f.Write(append(b, '\n'))
}

// reescreve o arquivo só com o que está dentro da janela de retenção
func rewriteJSONL[T any](name string, items []T) {
	_ = os.MkdirAll(historyDir, 0o755)
	tmp := filepath.Join(historyDir, name+".tmp")
	f, err := os.Create(tmp)
	if err != nil {
		return
	}
	w := bufio.NewWriter(f)
	for _, it := range items {
		b, _ := json.Marshal(it)
		_, _ = w.Write(append(b, '\n'))
	}
	_ = w.Flush()
	_ = f.Close()
	_ = os.Rename(tmp, filepath.Join(historyDir, name))
}

func (h *History) Load() {
	cut := time.Now().Add(-keepHistory).UnixMilli()
	all := readJSONL[Minute]("ping-minutos.jsonl")
	trs := readJSONL[TraceSummary]("traceroutes.jsonl")
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, m := range all {
		if m.T >= cut {
			h.minutes = append(h.minutes, m)
		}
	}
	for _, t := range trs {
		if t.T >= cut {
			h.traces = append(h.traces, t)
		}
	}
	if len(h.minutes) < len(all) {
		rewriteJSONL("ping-minutos.jsonl", h.minutes)
	}
	if len(h.traces) < len(trs) {
		rewriteJSONL("traceroutes.jsonl", h.traces)
	}
	log.Printf("[historico] %d minutos de ping e %d traceroutes carregados", len(h.minutes), len(h.traces))
}

func (h *History) addMinute(m Minute) {
	h.mu.Lock()
	h.minutes = append(h.minutes, m)
	h.mu.Unlock()
	appendJSONL("ping-minutos.jsonl", m)
}

func (h *History) addTrace(r Result, auto bool) TraceSummary {
	s := TraceSummary{T: time.Now().UnixMilli(), Key: r.Key, Name: r.Name, Host: r.Host, Auto: auto, Error: r.Error,
		ASPath: []string{}, Countries: []string{}}
	if r.Stats != nil {
		st := r.Stats
		s.DestIP, s.RTT, s.Hops, s.Reached, s.PathKm, s.WorstHop = st.DestIP, st.FinalRTT, st.HopsTotal, st.Reached, st.PathKm, st.WorstJump
		s.Countries = st.Countries
		for _, a := range st.ASNs {
			s.ASPath = append(s.ASPath, fmt.Sprintf("AS%d %s", a.ASN, a.Org))
		}
	}
	if r.Ping != nil {
		s.Loss, s.Jitter = r.Ping.LossPct, r.Ping.Jitter
	}
	h.mu.Lock()
	h.traces = append(h.traces, s)
	if r.Error == "" {
		h.last[r.Key] = r
	}
	h.mu.Unlock()
	appendJSONL("traceroutes.jsonl", s)
	return s
}

func (h *History) Last() map[string]Result {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[string]Result{}
	for k, v := range h.last {
		out[k] = v
	}
	return out
}

// ---------------------------------------------------------------- consulta

type SeriesPoint struct {
	T      int64    `json:"t"`
	Avg    *float64 `json:"avg"`
	Min    *float64 `json:"min"`
	Max    *float64 `json:"max"`
	Loss   float64  `json:"loss"` // %
	Jitter *float64 `json:"jitter"`
	Sent   int      `json:"sent"`
}

type HourStat struct {
	Hour   int      `json:"hour"`
	Median *float64 `json:"median"` // mediana das médias por minuto naquela hora do dia
	P95    *float64 `json:"p95"`
	Loss   float64  `json:"loss"`
	Sent   int      `json:"sent"`
}

func percentile(sorted []float64, p float64) float64 {
	i := int(math.Round(p * float64(len(sorted)-1)))
	return sorted[i]
}

// passos "bonitos" em minutos, para ~300 pontos por série
var steps = []int{1, 2, 5, 10, 15, 30, 60, 120, 240, 360, 720, 1440}

// GET /api/history?horas=24
func (h *History) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	hours, _ := strconv.ParseFloat(r.URL.Query().Get("horas"), 64)
	if hours <= 0 {
		hours = 24
	}
	now := time.Now()
	from := now.Add(-time.Duration(hours * float64(time.Hour))).UnixMilli()
	step := steps[len(steps)-1]
	for _, s := range steps {
		if hours*60/float64(s) <= 300 {
			step = s
			break
		}
	}
	stepMs := int64(step) * 60000

	targetsMu.Lock()
	keys := map[string]bool{}
	for _, t := range targets {
		keys[t.Key] = true
	}
	targetsMu.Unlock()

	type bin struct {
		sent, recv    int
		sum           float64
		min, max, jit float64
		jitN          int
	}
	bins := map[string]map[int64]*bin{}
	hourVals := map[string][24][]float64{}
	hourLoss := map[string]*[24][2]int{}

	var oldest int64
	h.mu.Lock()
	for _, m := range h.minutes {
		if keys[m.Key] && (oldest == 0 || m.T < oldest) {
			oldest = m.T
		}
		if m.T < from || !keys[m.Key] {
			continue
		}
		if bins[m.Key] == nil {
			bins[m.Key] = map[int64]*bin{}
			hourLoss[m.Key] = &[24][2]int{}
		}
		bt := m.T / stepMs * stepMs
		b := bins[m.Key][bt]
		if b == nil {
			b = &bin{min: math.Inf(1), max: math.Inf(-1)}
			bins[m.Key][bt] = b
		}
		b.sent += m.Sent
		b.recv += m.Recv
		if m.Avg != nil {
			b.sum += *m.Avg * float64(m.Recv)
			b.min, b.max = math.Min(b.min, *m.Min), math.Max(b.max, *m.Max)
		}
		if m.Jitter != nil {
			b.jit += *m.Jitter
			b.jitN++
		}
		hr := time.UnixMilli(m.T).Hour() // hora local
		hv := hourVals[m.Key]
		if m.Avg != nil {
			hv[hr] = append(hv[hr], *m.Avg)
		}
		hourVals[m.Key] = hv
		hourLoss[m.Key][hr][0] += m.Sent
		hourLoss[m.Key][hr][1] += m.Sent - m.Recv
	}
	var traces []TraceSummary
	for _, t := range h.traces {
		if t.T >= from && keys[t.Key] {
			traces = append(traces, t)
		}
	}
	h.mu.Unlock()

	series := map[string][]SeriesPoint{}
	for k, bm := range bins {
		var pts []SeriesPoint
		for t, b := range bm {
			p := SeriesPoint{T: t, Sent: b.sent}
			if b.sent > 0 {
				p.Loss = round(100*float64(b.sent-b.recv)/float64(b.sent), 1)
			}
			if b.recv > 0 {
				p.Avg, p.Min, p.Max = fp(round(b.sum/float64(b.recv), 2)), fp(b.min), fp(b.max)
			}
			if b.jitN > 0 {
				p.Jitter = fp(round(b.jit/float64(b.jitN), 2))
			}
			pts = append(pts, p)
		}
		sort.Slice(pts, func(i, j int) bool { return pts[i].T < pts[j].T })
		series[k] = pts
	}
	hourly := map[string][]HourStat{}
	for k, hv := range hourVals {
		var hs []HourStat
		for hr := 0; hr < 24; hr++ {
			s := HourStat{Hour: hr, Sent: hourLoss[k][hr][0]}
			if s.Sent > 0 {
				s.Loss = round(100*float64(hourLoss[k][hr][1])/float64(s.Sent), 2)
			}
			if v := hv[hr]; len(v) > 0 {
				sort.Float64s(v)
				s.Median, s.P95 = fp(round(percentile(v, 0.5), 1)), fp(round(percentile(v, 0.95), 1))
			}
			hs = append(hs, s)
		}
		hourly[k] = hs
	}
	if traces == nil {
		traces = []TraceSummary{}
	}
	writeJSON(w, 200, map[string]any{
		"from": from, "to": now.UnixMilli(), "step_min": step, "oldest": oldest,
		"series": series, "hourly": hourly, "traces": traces,
	})
}
