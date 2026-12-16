package main

// Ping contínuo (1 por segundo) para cada rota, transmitido ao vivo para a página
// via Server-Sent Events e agregado por minuto no histórico.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net"
	"net/http"
	"sync"
	"time"
)

const recentKeep = 300 // amostras recentes guardadas por rota (5 min)

type Sample struct {
	Key string   `json:"key"`
	T   int64    `json:"t"`   // unix ms
	RTT *float64 `json:"rtt"` // nil = perdido
}

type minuteAcc struct {
	start         int64
	sent, recv    int
	sum, min, max float64
	jitSum, last  float64
	jitN          int
	hasLast       bool
}

type liveTarget struct {
	host   string
	cancel context.CancelFunc
}

type Hub struct {
	mu      sync.Mutex
	running map[string]*liveTarget
	recent  map[string][]Sample
	acc     map[string]*minuteAcc
	subs    map[chan []byte]struct{}
}

var hub = &Hub{
	running: map[string]*liveTarget{},
	recent:  map[string][]Sample{},
	acc:     map[string]*minuteAcc{},
	subs:    map[chan []byte]struct{}{},
}

// Sync inicia/para pingers para bater com a lista de rotas.
func (h *Hub) Sync() {
	targetsMu.Lock()
	want := map[string]string{}
	for _, t := range targets {
		want[t.Key] = t.Host
	}
	targetsMu.Unlock()

	h.mu.Lock()
	defer h.mu.Unlock()
	for k, lt := range h.running {
		if host, ok := want[k]; !ok || host != lt.host {
			lt.cancel()
			delete(h.running, k)
			delete(h.recent, k)
			delete(h.acc, k)
		}
	}
	for k, host := range want {
		if _, ok := h.running[k]; !ok {
			ctx, cancel := context.WithCancel(context.Background())
			h.running[k] = &liveTarget{host: host, cancel: cancel}
			go h.pinger(ctx, k, host)
		}
	}
}

func (h *Hub) pinger(ctx context.Context, key, host string) {
	for ctx.Err() == nil {
		ip := host
		if addrs, err := net.DefaultResolver.LookupIP(ctx, "ip4", host); err == nil && len(addrs) > 0 {
			ip = addrs[0].String()
		}
		err := pingLoop(ctx, ip, func(rtt *float64) {
			h.add(Sample{Key: key, T: time.Now().UnixMilli(), RTT: rtt})
		})
		if err != nil && ctx.Err() == nil {
			log.Printf("[live] %s: %v", key, err)
		}
		// ping morreu (rede caiu, DNS mudou...): tenta de novo
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}

func (h *Hub) add(s Sample) {
	minute := s.T / 60000 * 60000
	var flushed *Minute

	h.mu.Lock()
	if _, ok := h.running[s.Key]; !ok { // rota removida
		h.mu.Unlock()
		return
	}
	r := append(h.recent[s.Key], s)
	if len(r) > recentKeep {
		r = r[len(r)-recentKeep:]
	}
	h.recent[s.Key] = r

	a := h.acc[s.Key]
	if a != nil && a.start != minute {
		flushed = a.toMinute(s.Key)
		a = nil
	}
	if a == nil {
		a = &minuteAcc{start: minute, min: math.Inf(1), max: math.Inf(-1)}
		h.acc[s.Key] = a
	}
	a.sent++
	if s.RTT != nil {
		v := *s.RTT
		a.recv++
		a.sum += v
		a.min, a.max = math.Min(a.min, v), math.Max(a.max, v)
		if a.hasLast {
			a.jitSum += math.Abs(v - a.last)
			a.jitN++
		}
		a.last, a.hasLast = v, true
	}
	h.mu.Unlock()

	h.broadcast("sample", s)
	if flushed != nil {
		history.addMinute(*flushed)
		h.broadcast("minute", flushed)
	}
}

func (a *minuteAcc) toMinute(key string) *Minute {
	m := &Minute{Key: key, T: a.start, Sent: a.sent, Recv: a.recv}
	if a.recv > 0 {
		m.Min, m.Max = fp(a.min), fp(a.max)
		m.Avg = fp(round(a.sum/float64(a.recv), 2))
	}
	if a.jitN > 0 {
		m.Jitter = fp(round(a.jitSum/float64(a.jitN), 2))
	}
	return m
}

func (h *Hub) broadcast(event string, v any) {
	b, _ := json.Marshal(v)
	msg := []byte(fmt.Sprintf("event: %s\ndata: %s\n\n", event, b))
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- msg:
		default: // cliente lento: descarta
		}
	}
}

// ServeHTTP é o endpoint SSE /api/live.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming não suportado", 500)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	ch := make(chan []byte, 512)

	h.mu.Lock()
	snap := map[string][]Sample{}
	for k, v := range h.recent {
		snap[k] = append([]Sample(nil), v...)
	}
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
	}()

	b, _ := json.Marshal(snap)
	fmt.Fprintf(w, "event: snapshot\ndata: %s\n\n", b)
	fl.Flush()

	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-ch:
			_, _ = w.Write(msg)
			fl.Flush()
		case <-tick.C:
			_, _ = w.Write([]byte(": ping\n\n"))
			fl.Flush()
		}
	}
}

// Summary devolve a média e a perda (%) das amostras recentes de uma rota.
func (h *Hub) Summary(key string, window time.Duration) (avg, loss float64, ok bool) {
	cut := time.Now().Add(-window).UnixMilli()
	h.mu.Lock()
	defer h.mu.Unlock()
	n, recv, sum := 0, 0, 0.0
	for _, s := range h.recent[key] {
		if s.T < cut {
			continue
		}
		n++
		if s.RTT != nil {
			recv++
			sum += *s.RTT
		}
	}
	if n == 0 || recv == 0 {
		return 0, 100, n > 0
	}
	return sum / float64(recv), 100 * float64(n-recv) / float64(n), true
}
