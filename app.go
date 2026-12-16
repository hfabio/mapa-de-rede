package main

// Inicialização do app: pasta de dados, configurações, log, servidor web e bandeja.

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

const appName = "mapa-de-rede"

// Settings ficam em config.json na pasta de dados; a bandeja altera "rede".
type Settings struct {
	Port string `json:"porta"`
	LAN  bool   `json:"rede"`
}

var (
	settingsMu sync.Mutex
	settings   = Settings{Port: "8765"}
)

func loadSettings() {
	if b, err := os.ReadFile("config.json"); err == nil {
		_ = json.Unmarshal(b, &settings)
	}
	if settings.Port == "" {
		settings.Port = "8765"
	}
}

func saveSettings() {
	settingsMu.Lock()
	defer settingsMu.Unlock()
	b, _ := json.MarshalIndent(settings, "", "  ")
	_ = os.WriteFile("config.json", b, 0o644)
}

// defaultDataDir: ~/Library/Application Support/mapa-de-rede (macOS),
// %AppData%\mapa-de-rede (Windows), ~/.config/mapa-de-rede (Linux).
func defaultDataDir() string {
	if d, err := os.UserConfigDir(); err == nil {
		return filepath.Join(d, appName)
	}
	return "."
}

// tolerantWriter escreve em vários destinos ignorando os que falham
// (no Windows sem console, stderr não existe).
type tolerantWriter []io.Writer

func (t tolerantWriter) Write(p []byte) (int, error) {
	for _, w := range t {
		_, _ = w.Write(p)
	}
	return len(p), nil
}

func setupLog() {
	const name = appName + ".log"
	if fi, err := os.Stat(name); err == nil && fi.Size() > 5<<20 {
		_ = os.Rename(name, name+".1")
	}
	f, err := os.OpenFile(name, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	log.SetOutput(tolerantWriter{os.Stderr, f})
}

// ---------------------------------------------------------------- servidor web

type webServer struct {
	mu      sync.Mutex
	handler http.Handler
	srv     *http.Server
	port    string
	lan     bool
}

var web *webServer

func (w *webServer) start(lan bool) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.srv != nil {
		_ = w.srv.Close() // fecha também as conexões ao vivo (SSE)
		w.srv = nil
	}
	addr := "127.0.0.1:" + w.port
	if lan {
		addr = ":" + w.port
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	w.srv = &http.Server{Handler: w.handler}
	w.lan = lan
	go func() { _ = w.srv.Serve(ln) }()
	log.Printf("servidor em http://localhost:%s (rede local: %v)", w.port, lan)
	for _, u := range w.lanURLs() {
		log.Printf("  na rede local: %s", u)
	}
	return nil
}

func (w *webServer) localURL() string { return "http://localhost:" + w.port }

func (w *webServer) lanURLs() []string {
	if !w.lan {
		return nil
	}
	var out []string
	for _, ip := range lanIPs() {
		out = append(out, fmt.Sprintf("http://%s:%s", ip, w.port))
	}
	return out
}

// alreadyRunning: a porta está ocupada por outra cópia deste app?
func alreadyRunning(port string) bool {
	c := http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get("http://127.0.0.1:" + port + "/api/targets")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}

// openURL abre um endereço (ou pasta) no programa padrão do sistema.
func openURL(u string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", u)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	if err := cmd.Start(); err != nil {
		log.Printf("não consegui abrir %s: %v", u, err)
		return
	}
	go func() { _ = cmd.Wait() }()
}

// ---------------------------------------------------------------- main

func main() {
	port := flag.String("porta", "", "porta HTTP (padrão 8765, ou a salva em config.json)")
	lan := flag.Bool("rede", false, "aceita conexões de outros aparelhos da rede local (ex.: celular no mesmo Wi-Fi)")
	every := flag.Duration("traceroute-a-cada", 30*time.Minute, "intervalo do traceroute automático de todas as rotas (0 desliga)")
	dataDir := flag.String("dados", defaultDataDir(), "pasta onde ficam histórico, rotas, cache e log")
	noTray := flag.Bool("sem-bandeja", false, "não mostra o ícone na bandeja (para servidores sem interface)")
	noOpen := flag.Bool("nao-abrir", false, "não abre o navegador ao iniciar")
	flag.Parse()
	if flag.NArg() > 0 { // compatível com ./mapa-de-rede 9000
		*port = flag.Arg(0)
	}

	if err := os.MkdirAll(*dataDir, 0o755); err != nil {
		log.Fatalf("não consegui criar a pasta de dados %s: %v", *dataDir, err)
	}
	if err := os.Chdir(*dataDir); err != nil {
		log.Fatalf("pasta de dados %s: %v", *dataDir, err)
	}
	setupLog()
	loadSettings()
	if *port != "" {
		settings.Port = *port
	}
	if *lan {
		settings.LAN = true
	}
	log.Printf("iniciando; dados em %s", *dataDir)

	loadCache()
	loadTargets()
	history.Load()

	web = &webServer{handler: newMux(), port: settings.Port}
	if err := web.start(settings.LAN); err != nil {
		if alreadyRunning(settings.Port) { // outra cópia já está aberta: só abre a página dela
			log.Printf("já está rodando em %s", web.localURL())
			if !*noOpen {
				openURL(web.localURL())
			}
			return
		}
		log.Fatalf("não consegui abrir a porta %s: %v", settings.Port, err)
	}

	hub.Sync()
	if *every > 0 {
		go autoTrace(*every)
	}

	if *noTray {
		if !*noOpen {
			openURL(web.localURL())
		}
		select {}
	}
	runTray(!*noOpen, *dataDir)
}

func shutdown(ctx context.Context) {
	web.mu.Lock()
	if web.srv != nil {
		_ = web.srv.Shutdown(ctx)
	}
	web.mu.Unlock()
}
