package main

// Partes da medição que não dependem do sistema operacional.

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	hopRe  = regexp.MustCompile(`^\s*(\d+)\s+(.*)$`)
	ipv4Re = regexp.MustCompile(`^\d+\.\d+\.\d+\.\d+$`)
	numRe  = regexp.MustCompile(`^\d+(\.\d+)?$`)
)

// isSilentHopLine diz se a linha do traceroute é um salto sem nenhuma resposta ("3  * * *").
func isSilentHopLine(line string) (isHop, silent bool) {
	m := hopRe.FindStringSubmatch(line)
	if m == nil {
		return false, false
	}
	for _, t := range strings.Fields(m[2]) {
		if t != "*" {
			return true, false
		}
	}
	return true, true
}

// parseTracerouteLines interpreta a saída do traceroute de macOS/Linux com -n:
//
//	1  192.168.0.1  3.984 ms  4.498 ms  3.914 ms
//	4  * * *
//	7  10.0.0.1  5.1 ms 10.0.0.2  6.0 ms *
func parseTracerouteLines(lines []string) []*Hop {
	var hops []*Hop
	for _, line := range lines {
		m := hopRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		ttl, _ := strconv.Atoi(m[1])
		h := newHop(ttl)
		var ips []string
		for _, tok := range strings.Fields(m[2]) {
			switch {
			case tok == "*":
				h.Sent++
				h.Lost++
			case ipv4Re.MatchString(tok) || strings.Contains(tok, ":"):
				if !contains(ips, tok) {
					ips = append(ips, tok)
				}
			case tok == "ms":
			case numRe.MatchString(tok):
				v, _ := strconv.ParseFloat(tok, 64)
				h.RTTs = append(h.RTTs, v)
				h.Sent++
			}
			// anotações como !H, !N são ignoradas
		}
		if len(ips) > 0 {
			h.IP = &ips[0]
			h.AltIPs = ips[1:]
		}
		hops = append(hops, h)
	}
	return trimSilentTail(hops)
}

func newHop(ttl int) *Hop {
	return &Hop{TTL: ttl, AltIPs: []string{}, RTTs: []float64{}, GeoAlts: []Geo{}}
}

// trimSilentTail descarta a cauda de saltos mudos (não acrescenta nada).
func trimSilentTail(hops []*Hop) []*Hop {
	for len(hops) > 0 && hops[len(hops)-1].IP == nil {
		hops = hops[:len(hops)-1]
	}
	return hops
}

// pingStats calcula as estatísticas a partir dos tempos recebidos e do total enviado.
func pingStats(rtts []float64, sent int) *Ping {
	p := &Ping{Sent: sent, Received: len(rtts)}
	if p.Sent > 0 {
		p.LossPct = fp(round(100*float64(p.Sent-p.Received)/float64(p.Sent), 1))
	}
	if len(rtts) == 0 {
		return p
	}
	mean, std := meanStd(rtts)
	jit := 0.0
	for i := 1; i < len(rtts); i++ {
		jit += math.Abs(rtts[i] - rtts[i-1])
	}
	if len(rtts) > 1 {
		jit /= float64(len(rtts) - 1)
	}
	s := append([]float64(nil), rtts...)
	sort.Float64s(s)
	p95 := int(float64(len(s)) * 0.95)
	if p95 > len(s)-1 {
		p95 = len(s) - 1
	}
	p.Min, p.Max = fp(s[0]), fp(s[len(s)-1])
	p.Avg, p.Stddev, p.Jitter = fp(round(mean, 2)), fp(round(std, 2)), fp(round(jit, 2))
	p.P50, p.P95 = fp(s[len(s)/2]), fp(s[p95])
	p.Samples = rtts
	return p
}
