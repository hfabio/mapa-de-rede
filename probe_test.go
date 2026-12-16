package main

import (
	"math"
	"strings"
	"testing"
)

func TestParseTracerouteLines(t *testing.T) {
	out := `traceroute to 8.8.8.8 (8.8.8.8), 30 hops max, 72 byte packets
 1  192.168.0.1  3.984 ms  4.498 ms  3.914 ms
 2  100.64.0.1  6.002 ms  5.741 ms  20.016 ms
 3  * * *
 4  10.0.0.1  5.1 ms 10.0.0.2  6.0 ms *
 5  8.8.8.8  33.755 ms  33.932 ms  32.821 ms
 6  * * *
 7  * * *`
	hops := parseTracerouteLines(strings.Split(out, "\n"))
	if len(hops) != 5 {
		t.Fatalf("esperava 5 saltos (cauda muda descartada), veio %d", len(hops))
	}
	if *hops[0].IP != "192.168.0.1" || len(hops[0].RTTs) != 3 || hops[0].Lost != 0 {
		t.Errorf("salto 1 errado: %+v", hops[0])
	}
	if hops[2].IP != nil || hops[2].Lost != 3 || hops[2].Sent != 3 {
		t.Errorf("salto 3 deveria ser mudo: %+v", hops[2])
	}
	h4 := hops[3]
	if *h4.IP != "10.0.0.1" || len(h4.AltIPs) != 1 || h4.AltIPs[0] != "10.0.0.2" || len(h4.RTTs) != 2 || h4.Lost != 1 {
		t.Errorf("salto 4 (dois roteadores) errado: ip=%v alt=%v rtts=%v lost=%d", *h4.IP, h4.AltIPs, h4.RTTs, h4.Lost)
	}
}

func TestSilentHopLine(t *testing.T) {
	cases := map[string][2]bool{
		" 3  * * *":                       {true, true},
		" 1  192.168.0.1  3.9 ms * *":    {true, false},
		"traceroute to 8.8.8.8 (8.8.8.8)": {false, false},
	}
	for line, want := range cases {
		hop, silent := isSilentHopLine(line)
		if hop != want[0] || silent != want[1] {
			t.Errorf("%q: hop=%v silent=%v, esperava %v", line, hop, silent, want)
		}
	}
}

func TestPingStats(t *testing.T) {
	p := pingStats([]float64{10, 12, 11, 30}, 5)
	if p.Received != 4 || *p.LossPct != 20 {
		t.Errorf("perda errada: recv=%d loss=%v", p.Received, *p.LossPct)
	}
	if *p.Min != 10 || *p.Max != 30 || *p.Avg != 15.75 {
		t.Errorf("min/avg/max errados: %v %v %v", *p.Min, *p.Avg, *p.Max)
	}
	if *p.Jitter != round((2.0+1+19)/3, 2) {
		t.Errorf("jitter errado: %v", *p.Jitter)
	}
	if empty := pingStats(nil, 3); *empty.LossPct != 100 || empty.Avg != nil {
		t.Errorf("sem respostas: %+v", empty)
	}
}

func TestHaversine(t *testing.T) {
	// São Paulo -> Rio de Janeiro ~ 360 km
	d := haversine(-23.55, -46.63, -22.91, -43.17)
	if math.Abs(d-360) > 15 {
		t.Errorf("SP-RJ deu %.0f km", d)
	}
}

func TestPickLocationRejectsImpossibleGeo(t *testing.T) {
	home := &Geo{Lat: -8.05, Lon: -34.88} // Recife
	anycastUS := Geo{Source: "a", Lat: 37.34, Lon: -121.89}
	brasilia := Geo{Source: "b", Lat: -15.78, Lon: -47.93} // ~1.660 km de Recife
	rtt := 28.0 // 28 ms permite no máximo ~2.950 km

	g, chk := pickLocation([]Geo{anycastUS, brasilia}, &rtt, home)
	if !chk.Plausible || g.Source != "b" {
		t.Errorf("deveria escolher Brasília (plausível), veio %s plausible=%v", g.Source, chk.Plausible)
	}
	g, chk = pickLocation([]Geo{anycastUS}, &rtt, home)
	if chk.Plausible {
		t.Errorf("Califórnia com 28 ms deveria ser impossível (%+v)", g)
	}
}

func TestAddTargetValidation(t *testing.T) {
	for _, bad := range []string{"-oops", "a b", "exemplo..com", "2001:db8::1", ""} {
		if _, err := addTarget("", bad); err == nil {
			t.Errorf("host %q deveria ser recusado", bad)
		}
	}
}
