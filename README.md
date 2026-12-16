# Mapa de rede

Descubra **por onde a sua internet passa** até chegar no Google, na Cloudflare, na AWS ou em qualquer outro endereço. O app mostra cada rota num mapa-múndi, com a latência ao vivo e um histórico para comparar horários. Ele fica rodando na bandeja do sistema e funciona no macOS, no Linux e no Windows.

Foi feito para responder a uma pergunta: *"minha operadora está me dando rotas ruins?"*

## O que ele faz

- **Traceroute de cada rota.** Descobre os roteadores do caminho até o destino, com 3 medições por salto (mín/méd/máx, desvio e perda).
- **Geolocalização de cada salto.** Usa duas bases públicas ([ipwho.is](https://ipwho.is) e [ipapi.is](https://ipapi.is)) e desenha a rota estimada no mapa.
- **Teste de física.** A luz na fibra anda ~200 km/ms, então com *x* ms de ida e volta um roteador está a no máximo ~*x* × 100 km de você. Quando a base de geolocalização contradiz isso, o app marca a posição como **impossível** e corrige. Isso é comum em IPs *anycast*: 8.8.8.8 e 1.1.1.1 aparecem nos EUA no cadastro, mas respondem em 30 ms no Brasil.
- **Ping contínuo.** Pinga cada rota 1 vez por segundo. Os cards mostram a latência atual, um gráfico dos últimos 2 minutos e média, jitter e perda do último minuto.
- **Histórico de 30 dias**, com:
  - gráficos de latência e de perda ao longo do tempo;
  - uma tabela **por hora do dia**, para ver se a rede piora à noite;
  - a lista de traceroutes, que avisa quando **a rota mudou**.
- **Traceroute automático** a cada 30 minutos, para o histórico ter dados de todos os horários.
- **Estatísticas por rota**:
  - distância percorrida contra a distância em linha reta (fator de desvio);
  - latência mínima teórica e quanto você paga acima dela;
  - países e redes (AS) atravessados;
  - o salto onde a latência mais aumenta.
- **Rotas próprias.** Adicione qualquer IP ou domínio pela página. Cada rota ganha uma cor.
- **Acesso pelo celular.** Deixe o app aberto no PC (de preferência no cabo) e acompanhe pelo celular no mesmo Wi-Fi.

## Instalação

Baixe o arquivo do seu sistema na [página de releases](https://github.com/hfabio/mapa-de-rede/releases). Builds de cada commit também ficam nos artefatos da aba [Actions](https://github.com/hfabio/mapa-de-rede/actions).

| Sistema | Arquivo | Como abrir |
|---|---|---|
| macOS (Apple Silicon e Intel) | `mapa-de-rede-macos-universal.zip` | Descompacte e arraste **Mapa de rede.app** para Aplicativos. |
| Windows 10/11 | `mapa-de-rede-windows-amd64.zip` | Descompacte e abra `mapa-de-rede.exe`. |
| Linux (x86-64 e ARM64) | `mapa-de-rede-linux-*.tar.gz` | Descompacte e rode `./mapa-de-rede`. |

**macOS:** o app não é assinado com uma conta de desenvolvedor da Apple, então na primeira vez o macOS bloqueia. Para liberar, clique com o botão direito no app → **Abrir** → **Abrir**. Se não funcionar, rode no Terminal:

```bash
xattr -dr com.apple.quarantine "/Applications/Mapa de rede.app"
```

**Windows:** o SmartScreen pode avisar que o app é desconhecido. Clique em **Mais informações** → **Executar assim mesmo**.

**Linux:** precisa do comando `traceroute` (`sudo apt install traceroute` ou `sudo dnf install traceroute`). O ícone na bandeja depende de o ambiente gráfico suportar *StatusNotifierItem*. KDE, XFCE e Cinnamon suportam. O GNOME precisa da extensão *AppIndicator*. Sem bandeja, use `-sem-bandeja` e abra a página no navegador.

## Como usar

Ao abrir o app, aparece um **ícone de rede** na bandeja (barra de menus no macOS) e a página abre no navegador.

- **Clique duplo no ícone:** abre a página.
- **Botão direito no ícone:** abre o menu, com:
  - **Abrir mapa de rede**;
  - **Permitir acesso pelo celular (Wi-Fi)**, que mostra no próprio menu o endereço para digitar no celular;
  - **Abrir pasta de dados** (histórico, rotas, log);
  - **Sair**.
- **Passar o mouse sobre o ícone:** mostra a latência atual de cada rota.

Se você abrir o app de novo com ele já rodando, ele só abre a página da cópia que já está aberta.

> Ao ligar o acesso pelo celular, **qualquer aparelho da mesma rede** pode ver a página, adicionar e remover rotas e disparar medições. Use em casa, não em Wi-Fi público. O sistema pode pedir permissão para o app aceitar conexões. Nesse caso, permita.

### Opções de linha de comando

| Opção | Padrão | O que faz |
|---|---|---|
| `-porta 8765` | `8765` | Porta da página. |
| `-rede` | desligado | Já começa com o acesso pela rede local ligado. |
| `-traceroute-a-cada 30m` | `30m` | Intervalo do traceroute automático (`0` desliga). |
| `-dados <pasta>` | veja abaixo | Onde guardar histórico, rotas, cache e log. |
| `-sem-bandeja` | desligado | Roda sem ícone na bandeja (servidor, Raspberry Pi, Linux sem bandeja). |
| `-nao-abrir` | desligado | Não abre o navegador ao iniciar. |

### Onde ficam os dados

| Sistema | Pasta |
|---|---|
| macOS | `~/Library/Application Support/mapa-de-rede` |
| Windows | `%AppData%\mapa-de-rede` |
| Linux | `~/.config/mapa-de-rede` |

Arquivos da pasta:
- `targets.json`: suas rotas;
- `config.json`: porta e acesso pela rede;
- `geo_cache.json`: cache das geolocalizações;
- `historico/ping-minutos.jsonl`: um resumo por minuto do ping de cada rota;
- `historico/traceroutes.jsonl`: um resumo de cada traceroute;
- `mapa-de-rede.log`: o log do app.

O histórico guarda os últimos 30 dias e só cresce enquanto o app está aberto.

## Como ler os resultados

- **Saltos privados** (`192.168.x`, `10.x`, `172.16–31.x`, `100.64–127.x`) são a sua rede e a rede interna da operadora (CGNAT). Não dá para geolocalizar esses IPs, então o mapa os mostra na sua casa. Se a latência dá um salto grande ainda num IP privado, o tempo está sendo gasto **dentro da rede da operadora**.
- **Saltos "mudos" (`*`)** são roteadores que não respondem ao traceroute. Isso não indica problema. Perda num salto do meio que não continua até o destino também costuma ser só o roteador limitando respostas.
- **Fator de desvio** é a distância percorrida dividida pela distância em linha reta. Perto de 1× é uma rota direta. Acima de 2× a rota faz um caminho bem mais longo que o necessário, por exemplo indo a São Paulo para chegar em Salvador.
- **Latência além do teórico** é quanto a medição fica acima do mínimo físico. Algo entre 5 e 20 ms é normal. Muito mais que isso aponta rota longa, congestionamento ou um equipamento lento no caminho.
- **Geolocalização por IP é aproximada.** As bases às vezes registram a sede da empresa em vez do roteador. O teste de física pega os erros grosseiros, mas não todos.

## Como funciona

- Escrito em **Go**. A página (HTML + [Leaflet](https://leafletjs.com) para o mapa) vai embutida no executável.
- **macOS e Linux:** usa os comandos `traceroute` e `ping` do sistema. No macOS o traceroute é feito por ICMP; no Linux, por UDP, para não precisar de root.
- **Windows:** usa direto a API `IcmpSendEcho`, a mesma do `tracert`. Não precisa de administrador e funciona em qualquer idioma do sistema.
- A página recebe o ping ao vivo por *Server-Sent Events* (`/api/live`).
- A bandeja usa [fyne.io/systray](https://github.com/fyne-io/systray).
- O mapa de fundo vem do Esri (World Dark Gray). A geolocalização dos IPs públicos do caminho é consultada no ipwho.is e no ipapi.is e fica em cache local. O seu IP público também é enviado a esses serviços para localizar a sua casa.

### API

| Método | Caminho | |
|---|---|---|
| GET | `/api/targets` | Lista as rotas. |
| POST | `/api/targets` | Adiciona uma rota: `{"host": "9.9.9.9", "name": "Quad9"}`. |
| DELETE | `/api/targets/{key}` | Remove uma rota. |
| GET | `/api/trace?target={key}` | Roda o traceroute + ping e devolve tudo. |
| GET | `/api/last` | Último traceroute de cada rota. |
| GET | `/api/live` | Ping ao vivo (Server-Sent Events). |
| GET | `/api/history?horas=24` | Séries por tempo, estatísticas por hora do dia e traceroutes. |

## Desenvolvimento

Precisa de Go (versão em `go.mod`). No macOS, a bandeja usa cgo, então também precisa das ferramentas de linha de comando do Xcode (`xcode-select --install`).

```bash
go run . -nao-abrir   # roda com o ícone na bandeja
go test ./...
```

Builds para outros sistemas a partir de qualquer máquina (Linux e Windows não usam cgo):

```bash
CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -o dist/mapa-de-rede .
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags "-H=windowsgui" -o dist/mapa-de-rede.exe .
```

`go run ./cmd/mkicon build` gera os ícones do app (PNG, ICO e o iconset do macOS).

O pipeline em `.github/workflows/build.yml`:
- roda os testes no macOS, no Linux e no Windows;
- gera o `.app` universal do macOS, o `.exe` do Windows (com ícone e sem janela de console) e os pacotes Linux;
- ao criar uma tag `v*`, por exemplo `git tag v0.1.0 && git push --tags`, publica tudo numa release.

### Estrutura

| Arquivo | |
|---|---|
| `app.go` | Inicialização, pasta de dados, configurações, servidor web. |
| `tray.go` | Ícone na bandeja e menu. |
| `main.go` | Rotas, geolocalização, análise de cada traceroute, API. |
| `probe_unix.go` / `probe_windows.go` | Traceroute e ping de cada sistema. |
| `live.go` | Ping contínuo e transmissão ao vivo. |
| `history.go` | Histórico em disco e consultas. |
| `internal/icon` | Desenho do ícone (gerado em código). |
| `web/index.html` | A página. |
