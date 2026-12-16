//go:build !windows

package main

// Medição em macOS e Linux usando os comandos traceroute e ping do sistema.

import (
	"bufio"
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// runTraceroute roda o traceroute com 3 sondas por salto e desiste depois de giveUp
// saltos seguidos sem resposta (destino que filtra ICMP).
//
// macOS: -I (ICMP), funciona sem root porque o traceroute do sistema é setuid.
// Linux: UDP (o padrão), porque -I exige root. Precisa do pacote "traceroute".
func runTraceroute(host string, maxHops, giveUp int) ([]*Hop, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 240*time.Second)
	defer cancel()
	args := []string{"-n", "-q", "3", "-w", "2", "-m", strconv.Itoa(maxHops), host}
	if runtime.GOOS == "darwin" {
		args = append([]string{"-I"}, args...)
	}
	if _, err := exec.LookPath("traceroute"); err != nil {
		return nil, "traceroute não encontrado: instale o pacote \"traceroute\" (ex.: sudo apt install traceroute)"
	}
	cmd := exec.CommandContext(ctx, "traceroute", args...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err.Error()
	}
	if err := cmd.Start(); err != nil {
		return nil, err.Error()
	}
	var lines []string
	silent := 0
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		line := sc.Text()
		lines = append(lines, line)
		if isHop, quiet := isSilentHopLine(line); isHop {
			if quiet {
				silent++
			} else {
				silent = 0
			}
		}
		if silent >= giveUp {
			_ = cmd.Process.Kill()
			lines = append(lines, fmt.Sprintf("(interrompido: %d saltos seguidos sem resposta)", silent))
			break
		}
	}
	_ = cmd.Wait()
	if ctx.Err() != nil {
		lines = append(lines, "(timeout)")
	}
	return parseTracerouteLines(lines), strings.Join(lines, "\n")
}

var (
	pingTimeRe = regexp.MustCompile(`icmp_seq=\d+ .*time[=<]([\d.]+) ms`)
	// macOS: "Request timeout for icmp_seq 5"; Linux com -O: "no answer yet for icmp_seq=5"
	pingLostRe = regexp.MustCompile(`^(Request timeout for icmp_seq|no answer yet for icmp_seq)`)
)

// pingTimeoutArg: -W é em milissegundos no macOS e em segundos no Linux.
func pingTimeoutArg() string {
	if runtime.GOOS == "darwin" {
		return "1000"
	}
	return "1"
}

// runPing manda count pings a cada 200 ms e devolve as estatísticas.
func runPing(host string, count int) *Ping {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	b, _ := exec.CommandContext(ctx, "ping", "-c", strconv.Itoa(count), "-i", "0.2", "-W", pingTimeoutArg(), host).Output()
	var rtts []float64
	for _, m := range pingTimeRe.FindAllStringSubmatch(string(b), -1) {
		v, _ := strconv.ParseFloat(m[1], 64)
		rtts = append(rtts, v)
	}
	return pingStats(rtts, count)
}

// pingLoop pinga 1 vez por segundo até ctx acabar, chamando emit com o tempo (nil = perdido).
func pingLoop(ctx context.Context, ip string, emit func(rtt *float64)) error {
	args := []string{"-i", "1", "-W", pingTimeoutArg(), ip}
	if runtime.GOOS == "linux" {
		args = append([]string{"-O"}, args...) // Linux só avisa perdas com -O
	}
	cmd := exec.CommandContext(ctx, "ping", args...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		line := sc.Text()
		if m := pingTimeRe.FindStringSubmatch(line); m != nil {
			v, _ := strconv.ParseFloat(m[1], 64)
			emit(&v)
		} else if pingLostRe.MatchString(line) {
			emit(nil)
		}
	}
	return cmd.Wait()
}
