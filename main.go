// Mapa de rede: roda traceroute/ping para alguns destinos, geolocaliza cada salto
// e serve uma página com o mapa e as estatísticas.
//
// Uso:  go run .            (ou: go build && ./mapa-de-rede [porta])
// Abra http://localhost:8765. Só usa a biblioteca padrão.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"math"
	"net"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed web
var webFS embed.FS

type Target struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Host  string `json:"host"`
	Color string `json:"color"`
}

// Destinos padrão; a lista atual (com os que você adicionar pela página) fica em targets.json.
var defaultTargets = []Target{
	{"google", "Google DNS", "8.8.8.8", "#338ced"},
	{"internet", "Internet (1.1.1.1)", "1.1.1.1", "#e76624"},
	{"aws", "AWS São Paulo", "dynamodb.sa-east-1.amazonaws.com", "#00a888"},
	{"cloudflare", "Cloudflare", "www.cloudflare.com", "#d28e05"},
}

const targetsFile = "targets.json"

// Paleta categórica validada para fundo escuro (contraste e daltonismo), em ordem fixa.
// Destino novo recebe a primeira cor que ninguém usa. Mais de 8 rotas repete cores.
var palette = []string{"#338ced", "#e76624", "#00a888", "#d28e05", "#e24d8b", "#0aac23", "#9887ef", "#eb6263"}

func nextColorLocked() string {
	used := map[string]bool{}
	for _, t := range targets {
		used[strings.ToLower(t.Color)] = true
	}
	for _, c := range palette {
		if !used[c] {
			return c
		}
	}
	return palette[len(targets)%len(palette)]
}

var (
	targetsMu sync.Mutex
	targets   []Target
)

func loadTargets() {
	targetsMu.Lock()
	defer targetsMu.Unlock()
	if b, err := os.ReadFile(targetsFile); err != nil || json.Unmarshal(b, &targets) != nil {
		targets = append([]Target(nil), defaultTargets...)
		return
	}
	// rotas salvas com cores de versões antigas recebem cores da paleta atual
	inPalette := map[string]bool{}
	for _, c := range palette {
		inPalette[c] = true
	}
	changed := false
	for i := range targets {
		if !inPalette[strings.ToLower(targets[i].Color)] {
			targets[i].Color = ""
			targets[i].Color = nextColorLocked()
			changed = true
		}
	}
	if changed {
		_ = saveTargetsLocked()
	}
}

func saveTargetsLocked() error {
	b, _ := json.MarshalIndent(targets, "", "  ")
	return os.WriteFile(targetsFile, b, 0o644)
}

func findTarget(key string) (Target, bool) {
	targetsMu.Lock()
	defer targetsMu.Unlock()
	for _, t := range targets {
		if t.Key == key {
			return t, true
		}
	}
	return Target{}, false
}

var hostnameRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*\.?$`)
var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

// addTarget valida o host (IPv4 ou nome que resolve para IPv4) e adiciona à lista.
func addTarget(name, host string) (Target, error) {
	host = strings.TrimSpace(strings.ToLower(host))
	name = strings.TrimSpace(name)
	// aceita também URL colada (https://exemplo.com/caminho)
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	if a, err := netip.ParseAddr(host); err == nil {
		if !a.Is4() {
			return Target{}, fmt.Errorf("só IPv4 por enquanto")
		}
	} else if len(host) > 253 || !hostnameRe.MatchString(host) {
		return Target{}, fmt.Errorf("host inválido: use um IP ou um nome como exemplo.com")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIP(ctx, "ip4", host)
	if err != nil || len(addrs) == 0 {
		return Target{}, fmt.Errorf("não consegui resolver %s", host)
	}
	if name == "" {
		name = host
	}
	if len(name) > 60 {
		name = name[:60]
	}

	targetsMu.Lock()
	defer targetsMu.Unlock()
	for _, t := range targets {
		if t.Host == host {
			return Target{}, fmt.Errorf("%s já está na lista (%s)", host, t.Name)
		}
	}
	base := "t-" + strings.Trim(slugRe.ReplaceAllString(host, "-"), "-")
	key := base
	for n := 2; ; n++ {
		taken := false
		for _, t := range targets {
			taken = taken || t.Key == key
		}
		if !taken {
			break
		}
		key = fmt.Sprintf("%s-%d", base, n)
	}
	t := Target{Key: key, Name: name, Host: host, Color: nextColorLocked()}
	targets = append(targets, t)
	if err := saveTargetsLocked(); err != nil {
		targets = targets[:len(targets)-1]
		return Target{}, err
	}
	return t, nil
}

func removeTarget(key string) bool {
	targetsMu.Lock()
	defer targetsMu.Unlock()
	for i, t := range targets {
		if t.Key == key {
			targets = append(targets[:i:i], targets[i+1:]...)
			_ = saveTargetsLocked()
			return true
		}
	}
	return false
}

// Luz na fibra ~ 200 km/ms; ida e volta => cada ms de RTT permite no máximo ~100 km.
const kmPerMsRTT = 100.0
const cacheFile = "geo_cache.json"

// ---------------------------------------------------------------- geolocalização

type Geo struct {
	Source    string  `json:"source"`
	IP        string  `json:"ip,omitempty"`
	Lat       float64 `json:"lat"`
	Lon       float64 `json:"lon"`
	City      string  `json:"city,omitempty"`
	Region    string  `json:"region,omitempty"`
	Country   string  `json:"country,omitempty"`
	CC        string  `json:"cc,omitempty"`
	ASN       int     `json:"asn,omitempty"`
	Org       string  `json:"org,omitempty"`
	ISP       string  `json:"isp,omitempty"`
	Estimated bool    `json:"estimated,omitempty"`
}

var (
	cacheMu  sync.Mutex
	geoCache = map[string][]Geo{}
	client   = &http.Client{Timeout: 8 * time.Second}
)

func loadCache() {
	if b, err := os.ReadFile(cacheFile); err == nil {
		_ = json.Unmarshal(b, &geoCache)
	}
}

func saveCacheLocked() {
	b, _ := json.MarshalIndent(geoCache, "", " ")
	_ = os.WriteFile(cacheFile, b, 0o644)
}

func getJSON(url string, v any) error {
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("User-Agent", "mapa-de-rede/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(v)
}

func ipwhois(ip string) (*Geo, error) {
	var d struct {
		Success     bool     `json:"success"`
		IP          string   `json:"ip"`
		Lat         *float64 `json:"latitude"`
		Lon         *float64 `json:"longitude"`
		City        string   `json:"city"`
		Region      string   `json:"region"`
		Country     string   `json:"country"`
		CountryCode string   `json:"country_code"`
		Connection  struct {
			ASN int    `json:"asn"`
			Org string `json:"org"`
			ISP string `json:"isp"`
		} `json:"connection"`
	}
	if err := getJSON("https://ipwho.is/"+ip, &d); err != nil {
		return nil, err
	}
	if !d.Success || d.Lat == nil {
		return nil, nil
	}
	org := d.Connection.Org
	if org == "" {
		org = d.Connection.ISP
	}
	return &Geo{Source: "ipwho.is", IP: d.IP, Lat: *d.Lat, Lon: *d.Lon, City: d.City, Region: d.Region,
		Country: d.Country, CC: d.CountryCode, ASN: d.Connection.ASN, Org: org, ISP: d.Connection.ISP}, nil
}

var asnRe = regexp.MustCompile(`^AS(\d+)\s*(.*)$`)

func ipapiis(ip string) (*Geo, error) {
	var d struct {
		IP      string   `json:"ip"`
		Bogon   bool     `json:"is_bogon"`
		Company string   `json:"company"`
		ASN     string   `json:"asn"`
		City    string   `json:"city"`
		Region  string   `json:"region"`
		Country string   `json:"country"`
		Lat     *float64 `json:"lat"`
		Lon     *float64 `json:"lon"`
	}
	if err := getJSON("https://api.ipapi.is/?q="+ip, &d); err != nil {
		return nil, err
	}
	if d.Bogon || d.Lat == nil {
		return nil, nil
	}
	g := &Geo{Source: "ipapi.is", IP: d.IP, Lat: *d.Lat, Lon: *d.Lon, City: d.City, Region: d.Region,
		Country: d.Country, Org: d.Company, ISP: d.Company}
	if m := asnRe.FindStringSubmatch(d.ASN); m != nil {
		g.ASN, _ = strconv.Atoi(m[1])
		if m[2] != "" {
			g.Org = m[2]
		}
	}
	return g, nil
}

// geolocate devolve um candidato por provedor (ipwho.is primeiro). ip vazio = seu IP público.
func geolocate(ip string) []Geo {
	key := ip
	if key == "" {
		key = "_self"
	}
	cacheMu.Lock()
	if c, ok := geoCache[key]; ok {
		cacheMu.Unlock()
		return c
	}
	cacheMu.Unlock()

	providers := []func(string) (*Geo, error){ipwhois, ipapiis}
	res := make([]*Geo, len(providers))
	var wg sync.WaitGroup
	for i, fn := range providers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			g, err := fn(ip)
			if err != nil {
				log.Printf("[geo] provedor %d (%s) falhou: %v", i, ip, err)
			}
			res[i] = g
		}()
	}
	wg.Wait()
	var cands []Geo
	for _, g := range res {
		if g != nil {
			cands = append(cands, *g)
		}
	}
	if len(cands) > 0 {
		cacheMu.Lock()
		geoCache[key] = cands
		saveCacheLocked()
		cacheMu.Unlock()
	}
	return cands
}

func haversine(lat1, lon1, lat2, lon2 float64) float64 {
	r := math.Pi / 180
	dlat, dlon := (lat2-lat1)*r, (lon2-lon1)*r
	h := math.Pow(math.Sin(dlat/2), 2) + math.Cos(lat1*r)*math.Cos(lat2*r)*math.Pow(math.Sin(dlon/2), 2)
	return 6371 * 2 * math.Asin(math.Sqrt(h))
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

func isPrivate(ip string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return true
	}
	return a.IsPrivate() || cgnat.Contains(a) || a.IsLoopback() || a.IsLinkLocalUnicast()
}

var (
	homeMu sync.Mutex
	home   *Geo
)

func homeLocation() (*Geo, error) {
	homeMu.Lock()
	defer homeMu.Unlock()
	if home == nil {
		c := geolocate("")
		if len(c) == 0 {
			return nil, fmt.Errorf("não consegui descobrir seu IP público / localização")
		}
		home = &c[0]
	}
	return home, nil
}

// ---------------------------------------------------------------- medição

type GeoCheck struct {
	Plausible  bool `json:"plausible"`
	Private    bool `json:"private,omitempty"`
	LimitKm    int  `json:"limit_km,omitempty"`
	DistHomeKm int  `json:"dist_home_km,omitempty"`
}

type Hop struct {
	TTL         int       `json:"ttl"`
	IP          *string   `json:"ip"`
	AltIPs      []string  `json:"alt_ips"`
	RTTs        []float64 `json:"rtts"`
	Sent        int       `json:"sent"`
	Lost        int       `json:"lost"`
	Min         *float64  `json:"min"`
	Avg         *float64  `json:"avg"`
	Max         *float64  `json:"max"`
	Stddev      *float64  `json:"stddev"`
	LossPct     *float64  `json:"loss_pct"`
	Delta       *float64  `json:"delta"`
	Hostname    *string   `json:"hostname"`
	Private     bool      `json:"private"`
	Geo         *Geo      `json:"geo"`
	GeoCheck    *GeoCheck `json:"geo_check"`
	GeoAlts     []Geo     `json:"geo_alts"`
	GeoReported *Geo      `json:"geo_reported,omitempty"`
}

func fp(v float64) *float64 { return &v }
func round(v float64, d int) float64 {
	p := math.Pow(10, float64(d))
	return math.Round(v*p) / p
}

func meanStd(xs []float64) (mean, std float64) {
	for _, x := range xs {
		mean += x
	}
	mean /= float64(len(xs))
	for _, x := range xs {
		std += (x - mean) * (x - mean)
	}
	return mean, math.Sqrt(std / float64(len(xs)))
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

type Ping struct {
	Sent     int       `json:"sent"`
	Received int       `json:"received"`
	LossPct  *float64  `json:"loss_pct"`
	Min      *float64  `json:"min,omitempty"`
	Avg      *float64  `json:"avg,omitempty"`
	Max      *float64  `json:"max,omitempty"`
	Stddev   *float64  `json:"stddev,omitempty"`
	Jitter   *float64  `json:"jitter,omitempty"`
	P50      *float64  `json:"p50,omitempty"`
	P95      *float64  `json:"p95,omitempty"`
	Samples  []float64 `json:"samples,omitempty"`
}

func rdns(ip string) *string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	names, err := net.DefaultResolver.LookupAddr(ctx, ip)
	if err != nil || len(names) == 0 {
		return nil
	}
	n := strings.TrimSuffix(names[0], ".")
	return &n
}

// pickLocation escolhe o candidato fisicamente plausível (distância de casa <= limite pela velocidade da luz).
// Entre os plausíveis fica com o provedor principal; se nenhum for plausível, devolve o mais próximo.
func pickLocation(cands []Geo, minRTT *float64, h *Geo) (*Geo, *GeoCheck) {
	if len(cands) == 0 {
		return nil, nil
	}
	rtt := 1.0
	if minRTT != nil && *minRTT > rtt {
		rtt = *minRTT
	}
	limit := rtt*kmPerMsRTT + 150 // folga p/ imprecisão da geo da casa
	best, bestD := -1, math.Inf(1)
	for i, c := range cands {
		d := haversine(h.Lat, h.Lon, c.Lat, c.Lon)
		if d <= limit {
			g := c
			return &g, &GeoCheck{Plausible: true, LimitKm: int(math.Round(limit)), DistHomeKm: int(math.Round(d))}
		}
		if d < bestD {
			best, bestD = i, d
		}
	}
	g := cands[best]
	return &g, &GeoCheck{Plausible: false, LimitKm: int(math.Round(limit)), DistHomeKm: int(math.Round(bestD))}
}

func altsExcept(cands []Geo, skip ...*Geo) []Geo {
	out := []Geo{}
	for _, c := range cands {
		dup := false
		for _, s := range skip {
			if s != nil && s.Source == c.Source {
				dup = true
			}
		}
		if !dup {
			out = append(out, c)
		}
	}
	return out
}

type ASInfo struct {
	ASN int    `json:"asn"`
	Org string `json:"org"`
}
type Jump struct {
	TTL   int     `json:"ttl"`
	IP    *string `json:"ip"`
	Delta float64 `json:"delta"`
}
type Stats struct {
	DestIP             string   `json:"dest_ip"`
	Reached            bool     `json:"reached"`
	HopsTotal          int      `json:"hops_total"`
	HopsResponding     int      `json:"hops_responding"`
	HopsSilent         int      `json:"hops_silent"`
	HopsPrivate        int      `json:"hops_private"`
	FinalRTT           *float64 `json:"final_rtt_ms"`
	PathKm             int      `json:"path_km"`
	DirectKm           *int     `json:"direct_km"`
	Stretch            *float64 `json:"stretch"`
	TheoreticalMinRTT  *float64 `json:"theoretical_min_rtt_ms"`
	LatencyOverhead    *float64 `json:"latency_overhead_ms"`
	Countries          []string `json:"countries"`
	ASNs               []ASInfo `json:"asns"`
	ForeignHops        []int    `json:"foreign_hops"`
	WorstJump          *Jump    `json:"worst_jump"`
	ImplausibleGeoHops []int    `json:"implausible_geo_hops"`
	DurationS          float64  `json:"duration_s"`
}
type Dest struct {
	IP       string    `json:"ip"`
	Geo      *Geo      `json:"geo"`
	Check    *GeoCheck `json:"check"`
	Reported *Geo      `json:"reported"`
	Alts     []Geo     `json:"alts"`
}
type Result struct {
	Target
	Home       *Geo   `json:"home,omitempty"`
	Hops       []*Hop `json:"hops,omitempty"`
	Ping       *Ping  `json:"ping,omitempty"`
	Dest       *Dest  `json:"dest,omitempty"`
	Stats      *Stats `json:"stats,omitempty"`
	Raw        string `json:"raw,omitempty"`
	MeasuredAt string `json:"measured_at,omitempty"`
	Error      string `json:"error,omitempty"`
}

var (
	inflightMu sync.Mutex
	inflight   = map[string]*flight{}
)

type flight struct {
	done chan struct{}
	res  Result
}

// traceTarget roda (ou aguarda, se já estiver rodando) o traceroute de uma rota.
// fresh=false indica que o resultado veio de uma medição que outro pedido já tinha iniciado.
func traceTarget(t Target) (res Result, fresh bool) {
	inflightMu.Lock()
	if f, ok := inflight[t.Key]; ok {
		inflightMu.Unlock()
		<-f.done
		return f.res, false
	}
	f := &flight{done: make(chan struct{})}
	inflight[t.Key] = f
	inflightMu.Unlock()

	f.res = doTrace(t)
	inflightMu.Lock()
	delete(inflight, t.Key)
	inflightMu.Unlock()
	close(f.done)
	return f.res, true
}

func doTrace(t Target) Result {
	h, err := homeLocation()
	if err != nil {
		return Result{Target: t, Error: err.Error()}
	}
	started := time.Now()
	addrs, err := net.LookupIP(t.Host)
	var destIP string
	for _, a := range addrs {
		if a.To4() != nil {
			destIP = a.String()
			break
		}
	}
	if err != nil || destIP == "" {
		return Result{Target: t, Error: fmt.Sprintf("DNS falhou: %v", err)}
	}

	var hops []*Hop
	var raw string
	var ping *Ping
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); hops, raw = runTraceroute(destIP, 30, 5) }()
	go func() { defer wg.Done(); ping = runPing(destIP, 20) }()
	wg.Wait()

	// geolocalização e DNS reverso em paralelo
	geos := map[string][]Geo{}
	names := map[string]*string{}
	var mu sync.Mutex
	want := map[string]bool{destIP: true}
	for _, hp := range hops {
		if hp.IP != nil {
			want[*hp.IP] = true
		}
	}
	sem := make(chan struct{}, 8)
	for ip := range want {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			var g []Geo
			if !isPrivate(ip) {
				g = geolocate(ip)
			}
			n := rdns(ip)
			mu.Lock()
			geos[ip], names[ip] = g, n
			mu.Unlock()
		}()
	}
	wg.Wait()

	prev := 0.0
	for _, hp := range hops {
		if n := len(hp.RTTs); n > 0 {
			mean, std := meanStd(hp.RTTs)
			mn, mx := hp.RTTs[0], hp.RTTs[0]
			for _, v := range hp.RTTs {
				mn, mx = math.Min(mn, v), math.Max(mx, v)
			}
			hp.Min, hp.Max, hp.Avg, hp.Stddev = fp(mn), fp(mx), fp(round(mean, 2)), fp(round(std, 2))
			hp.Delta = fp(round(mean-prev, 2))
			prev = round(mean, 2)
		}
		if hp.Sent > 0 {
			hp.LossPct = fp(round(100*float64(hp.Lost)/float64(hp.Sent), 1))
		}
		if hp.IP == nil {
			continue
		}
		ip := *hp.IP
		hp.Hostname = names[ip]
		hp.Private = isPrivate(ip)
		if hp.Private {
			hp.Geo = &Geo{Source: "casa (IP privado)", Lat: h.Lat, Lon: h.Lon, City: h.City, Country: h.Country, Org: "rede privada / CGNAT"}
			hp.GeoCheck = &GeoCheck{Plausible: true, Private: true}
		} else {
			cands := geos[ip]
			hp.Geo, hp.GeoCheck = pickLocation(cands, hp.Min, h)
			hp.GeoAlts = altsExcept(cands, hp.Geo)
		}
	}

	// Geolocalização fisicamente impossível (anycast, sede da empresa...): guarda a declarada
	// e estima a posição como a do último salto plausível.
	lastOK := Geo{Lat: h.Lat, Lon: h.Lon, City: h.City, Country: h.Country}
	estimate := func(g *Geo) *Geo {
		e := *g
		e.Lat, e.Lon, e.City, e.Country, e.Estimated = lastOK.Lat, lastOK.Lon, lastOK.City, lastOK.Country, true
		return &e
	}
	var implausible []int
	for _, hp := range hops {
		if hp.Geo == nil {
			continue
		}
		if hp.GeoCheck != nil && hp.GeoCheck.Plausible {
			lastOK = *hp.Geo
		} else {
			hp.GeoReported = hp.Geo
			hp.Geo = estimate(hp.Geo)
			implausible = append(implausible, hp.TTL)
		}
	}

	reached := false
	for _, hp := range hops {
		if hp.IP != nil && *hp.IP == destIP {
			reached = true
		}
	}
	destCands := geos[destIP]
	destGeo, destCheck := pickLocation(destCands, ping.Min, h)
	var destReported *Geo
	if destGeo != nil && destCheck != nil && !destCheck.Plausible {
		destReported = destGeo
		destGeo = estimate(destGeo)
	}

	// ---- estatísticas da rota
	type pt struct{ lat, lon float64 }
	pts := []pt{{h.Lat, h.Lon}}
	add := func(lat, lon float64) {
		l := pts[len(pts)-1]
		if haversine(l.lat, l.lon, lat, lon) > 1 {
			pts = append(pts, pt{lat, lon})
		}
	}
	for _, hp := range hops {
		if hp.Geo != nil {
			add(hp.Geo.Lat, hp.Geo.Lon)
		}
	}
	if destGeo != nil {
		add(destGeo.Lat, destGeo.Lon)
	}
	pathKm := 0.0
	for i := 1; i < len(pts); i++ {
		pathKm += haversine(pts[i-1].lat, pts[i-1].lon, pts[i].lat, pts[i].lon)
	}

	st := &Stats{DestIP: destIP, Reached: reached, HopsTotal: len(hops), PathKm: int(math.Round(pathKm)),
		Countries: []string{}, ASNs: []ASInfo{}, ForeignHops: []int{}, ImplausibleGeoHops: implausible}
	if st.ImplausibleGeoHops == nil {
		st.ImplausibleGeoHops = []int{}
	}
	var worst *Hop
	for _, hp := range hops {
		if hp.Delta != nil && (worst == nil || *hp.Delta > *worst.Delta) {
			worst = hp
		}
		if hp.IP == nil {
			continue
		}
		st.HopsResponding++
		if hp.Private {
			st.HopsPrivate++
			continue
		}
		g := hp.Geo
		if g == nil {
			continue
		}
		if g.Country != "" && !contains(st.Countries, g.Country) {
			st.Countries = append(st.Countries, g.Country)
		}
		if g.ASN != 0 {
			seen := false
			for _, a := range st.ASNs {
				seen = seen || a.ASN == g.ASN
			}
			if !seen {
				st.ASNs = append(st.ASNs, ASInfo{g.ASN, g.Org})
			}
		}
		if g.Country != "" && g.Country != h.Country && !g.Estimated {
			st.ForeignHops = append(st.ForeignHops, hp.TTL)
		}
	}
	st.HopsSilent = st.HopsTotal - st.HopsResponding
	if worst != nil {
		st.WorstJump = &Jump{worst.TTL, worst.IP, *worst.Delta}
	}
	if ping.Avg != nil {
		st.FinalRTT = ping.Avg
	} else if reached && len(hops) > 0 {
		st.FinalRTT = hops[len(hops)-1].Avg
	}
	if destGeo != nil {
		d := haversine(h.Lat, h.Lon, destGeo.Lat, destGeo.Lon)
		dk := int(math.Round(d))
		st.DirectKm = &dk
		st.TheoreticalMinRTT = fp(round(d/kmPerMsRTT, 2))
		if d > 50 {
			st.Stretch = fp(round(pathKm/d, 2))
		}
		if st.FinalRTT != nil {
			st.LatencyOverhead = fp(round(*st.FinalRTT-d/kmPerMsRTT, 1))
		}
	}
	st.DurationS = round(time.Since(started).Seconds(), 1)

	return Result{
		Target: t, Home: h, Hops: hops, Ping: ping, Stats: st, Raw: raw,
		Dest:       &Dest{IP: destIP, Geo: destGeo, Check: destCheck, Reported: destReported, Alts: altsExcept(destCands, destGeo, destReported)},
		MeasuredAt: time.Now().Format("2006-01-02 15:04:05"),
	}
}

// ---------------------------------------------------------------- HTTP

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// newMux monta as rotas HTTP: a página (embutida) e a API.
func newMux() *http.ServeMux {
	mux := http.NewServeMux()
	static, _ := fs.Sub(webFS, "web")
	mux.Handle("/", http.FileServer(http.FS(static)))
	mux.HandleFunc("GET /api/targets", func(w http.ResponseWriter, r *http.Request) {
		targetsMu.Lock()
		list := append([]Target{}, targets...)
		targetsMu.Unlock()
		writeJSON(w, 200, list)
	})
	// POST exige JSON: assim outro site aberto no navegador não consegue mexer na lista
	// (o navegador faria um preflight CORS que este servidor não aceita).
	mux.HandleFunc("POST /api/targets", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			writeJSON(w, 415, map[string]string{"error": "envie JSON"})
			return
		}
		var in struct{ Name, Host string }
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
			writeJSON(w, 400, map[string]string{"error": "JSON inválido"})
			return
		}
		t, err := addTarget(in.Name, in.Host)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		log.Printf("destino adicionado: %s (%s)", t.Name, t.Host)
		hub.Sync()
		writeJSON(w, 201, t)
	})
	mux.HandleFunc("DELETE /api/targets/{key}", func(w http.ResponseWriter, r *http.Request) {
		if !removeTarget(r.PathValue("key")) {
			writeJSON(w, 404, map[string]string{"error": "destino não encontrado"})
			return
		}
		hub.Sync()
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	mux.HandleFunc("/api/home", func(w http.ResponseWriter, r *http.Request) {
		h, err := homeLocation()
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, h)
	})
	mux.HandleFunc("/api/trace", func(w http.ResponseWriter, r *http.Request) {
		t, ok := findTarget(r.URL.Query().Get("target"))
		if !ok {
			writeJSON(w, 400, map[string]string{"error": "destino desconhecido"})
			return
		}
		log.Printf("trace %s (%s)", t.Key, t.Host)
		res, fresh := traceTarget(t)
		if fresh {
			recordTrace(res, false)
		}
		code := 200
		if res.Error != "" {
			code = 500
		}
		writeJSON(w, code, res)
	})

	mux.Handle("GET /api/live", hub)
	mux.Handle("GET /api/history", history)
	mux.HandleFunc("GET /api/last", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, history.Last())
	})
	return mux
}

// lanIPs lista os IPv4 privados das interfaces ativas (os endereços que o celular usa).
func lanIPs() []string {
	var out []string
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() {
				out = append(out, n.IP.String())
			}
		}
	}
	return out
}

// recordTrace guarda no histórico e avisa as páginas abertas.
func recordTrace(res Result, auto bool) {
	sum := history.addTrace(res, auto)
	if res.Error == "" {
		hub.broadcast("trace", map[string]any{"result": res, "summary": sum})
	}
}

// autoTrace mede todas as rotas periodicamente, para o histórico ter dados de todos os horários.
func autoTrace(every time.Duration) {
	run := func() {
		targetsMu.Lock()
		list := append([]Target{}, targets...)
		targetsMu.Unlock()
		var wg sync.WaitGroup
		for _, t := range list {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if res, fresh := traceTarget(t); fresh {
					recordTrace(res, true)
				}
			}()
		}
		wg.Wait()
		log.Printf("[auto] traceroute de %d rotas concluído", len(list))
	}
	run()
	for range time.Tick(every) {
		run()
	}
}
