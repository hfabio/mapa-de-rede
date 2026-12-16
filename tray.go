package main

// Ícone na bandeja do sistema (barra de menus no macOS, área de notificação no
// Windows, StatusNotifier no Linux). Clique duplo abre a página; botão direito abre o menu.

import (
	"context"
	"fmt"
	"log"
	"runtime"
	"strings"
	"sync"
	"time"

	"fyne.io/systray"
	"github.com/hfabio/mapa-de-rede/internal/icon"
)

const doubleClickWindow = 500 * time.Millisecond

func runTray(openOnStart bool, dataDir string) {
	systray.Run(func() { onTrayReady(openOnStart, dataDir) }, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		shutdown(ctx)
		log.Printf("encerrado")
	})
}

func onTrayReady(openOnStart bool, dataDir string) {
	switch runtime.GOOS {
	case "darwin":
		// ícone "template": o macOS pinta de preto ou branco conforme o tema da barra
		systray.SetTemplateIcon(icon.PNG(44, true), icon.PNG(44, false))
	case "windows":
		systray.SetIcon(icon.ICO(16, 24, 32, 48))
	default:
		systray.SetIcon(icon.PNG(64, false))
	}
	systray.SetTitle("")
	systray.SetTooltip("Mapa de rede")

	mOpen := systray.AddMenuItem("Abrir mapa de rede", "Abre a página no navegador")
	mAddr := systray.AddMenuItem("", "Endereço da página")
	mAddr.Disable()
	systray.AddSeparator()
	mLAN := systray.AddMenuItemCheckbox("Permitir acesso pelo celular (Wi-Fi)",
		"Outros aparelhos da mesma rede local podem abrir a página", settings.LAN)
	mFolder := systray.AddMenuItem("Abrir pasta de dados", "Histórico, rotas, cache e log")
	systray.AddSeparator()
	mQuit := systray.AddMenuItem("Sair", "Encerra o mapa de rede")

	updateAddr := func() {
		web.mu.Lock()
		urls := web.lanURLs()
		local := web.localURL()
		web.mu.Unlock()
		if len(urls) > 0 {
			mAddr.SetTitle("No celular: " + strings.Join(urls, "  "))
		} else {
			mAddr.SetTitle("Só neste computador: " + local)
		}
	}
	updateAddr()

	// clique duplo = dois cliques com o botão esquerdo em menos de 0,5 s
	var clickMu sync.Mutex
	var lastClick time.Time
	systray.SetOnTapped(func() {
		clickMu.Lock()
		defer clickMu.Unlock()
		if time.Since(lastClick) < doubleClickWindow {
			lastClick = time.Time{}
			openURL(web.localURL())
			return
		}
		lastClick = time.Now()
	})

	if openOnStart {
		openURL(web.localURL())
	}

	go func() {
		for {
			select {
			case <-mOpen.ClickedCh:
				openURL(web.localURL())
			case <-mLAN.ClickedCh:
				want := !mLAN.Checked()
				if err := web.start(want); err != nil {
					log.Printf("não consegui mudar o acesso pela rede: %v", err)
					_ = web.start(!want)
					continue
				}
				if want {
					mLAN.Check()
				} else {
					mLAN.Uncheck()
				}
				settingsMu.Lock()
				settings.LAN = want
				settingsMu.Unlock()
				saveSettings()
				updateAddr()
			case <-mFolder.ClickedCh:
				openURL(dataDir)
			case <-mQuit.ClickedCh:
				systray.Quit()
				return
			}
		}
	}()

	// dica com a latência ao vivo de cada rota
	go func() {
		for range time.Tick(5 * time.Second) {
			systray.SetTooltip(trayTooltip())
		}
	}()
}

func trayTooltip() string {
	lines := []string{"Mapa de rede"}
	targetsMu.Lock()
	list := append([]Target{}, targets...)
	targetsMu.Unlock()
	for _, t := range list {
		avg, loss, ok := hub.Summary(t.Key, 60*time.Second)
		if !ok {
			continue
		}
		s := fmt.Sprintf("%s: %.0f ms", t.Name, avg)
		if loss > 0 {
			s += fmt.Sprintf(" (%.0f%% perda)", loss)
		}
		lines = append(lines, s)
	}
	tip := strings.Join(lines, "\n")
	if runtime.GOOS == "windows" && len([]rune(tip)) > 120 { // limite da dica no Windows
		tip = string([]rune(tip)[:120])
	}
	return tip
}
