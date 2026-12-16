//go:build windows

package main

// Medição no Windows usando a API IcmpSendEcho (iphlpapi.dll), a mesma que o
// tracert e o ping usam. Não precisa de administrador e não depende do idioma
// do sistema (a saída do ping/tracert do Windows é traduzida).

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	iphlpapi            = syscall.NewLazyDLL("iphlpapi.dll")
	procIcmpCreateFile  = iphlpapi.NewProc("IcmpCreateFile")
	procIcmpCloseHandle = iphlpapi.NewProc("IcmpCloseHandle")
	procIcmpSendEcho    = iphlpapi.NewProc("IcmpSendEcho")
)

const (
	ipSuccess           = 0
	ipTTLExpiredTransit = 11013
	invalidHandle       = ^uintptr(0)
)

// IP_OPTION_INFORMATION
type ipOptionInformation struct {
	TTL         uint8
	Tos         uint8
	Flags       uint8
	OptionsSize uint8
	OptionsData uintptr
}

// ICMP_ECHO_REPLY
type icmpEchoReply struct {
	Address       uint32
	Status        uint32
	RoundTripTime uint32
	DataSize      uint16
	Reserved      uint16
	Data          uintptr
	Options       ipOptionInformation
}

type icmpResult struct {
	from   string  // quem respondeu (roteador ou destino)
	rtt    float64 // ms (resolução de 1 ms no Windows)
	status uint32
}

// icmpEcho manda um echo request com o TTL dado. ok=false se ninguém respondeu.
func icmpEcho(dst net.IP, ttl uint8, timeout time.Duration) (icmpResult, bool) {
	h, _, _ := procIcmpCreateFile.Call()
	if h == invalidHandle || h == 0 {
		return icmpResult{}, false
	}
	defer procIcmpCloseHandle.Call(h)

	payload := []byte("mapa-de-rede-icmp-probe-32bytes!")
	opts := ipOptionInformation{TTL: ttl}
	reply := make([]byte, int(unsafe.Sizeof(icmpEchoReply{}))+len(payload)+256)
	addr := binary.LittleEndian.Uint32(dst.To4()) // in_addr: bytes na ordem da rede

	n, _, _ := procIcmpSendEcho.Call(h, uintptr(addr),
		uintptr(unsafe.Pointer(&payload[0])), uintptr(len(payload)),
		uintptr(unsafe.Pointer(&opts)),
		uintptr(unsafe.Pointer(&reply[0])), uintptr(len(reply)),
		uintptr(timeout.Milliseconds()))
	if n == 0 {
		return icmpResult{}, false
	}
	r := (*icmpEchoReply)(unsafe.Pointer(&reply[0]))
	ip := make(net.IP, 4)
	binary.LittleEndian.PutUint32(ip, r.Address)
	return icmpResult{from: ip.String(), rtt: float64(r.RoundTripTime), status: r.Status}, true
}

func runTraceroute(host string, maxHops, giveUp int) ([]*Hop, string) {
	dst := net.ParseIP(host).To4()
	if dst == nil {
		return nil, "traceroute: só IPv4"
	}
	var hops []*Hop
	var raw []string
	raw = append(raw, fmt.Sprintf("traceroute (ICMP) para %s, %d saltos no máximo", host, maxHops))
	silent := 0
	for ttl := 1; ttl <= maxHops; ttl++ {
		h := newHop(ttl)
		var ips []string
		var cols []string
		reached := false
		for probe := 0; probe < 3; probe++ {
			h.Sent++
			res, ok := icmpEcho(dst, uint8(ttl), 2*time.Second)
			if !ok || (res.status != ipSuccess && res.status != ipTTLExpiredTransit) {
				h.Lost++
				cols = append(cols, "*")
				continue
			}
			if !contains(ips, res.from) {
				ips = append(ips, res.from)
				cols = append(cols, res.from)
			}
			h.RTTs = append(h.RTTs, res.rtt)
			cols = append(cols, fmt.Sprintf("%.0f ms", res.rtt))
			if res.status == ipSuccess {
				reached = true
			}
		}
		if len(ips) > 0 {
			h.IP = &ips[0]
			h.AltIPs = ips[1:]
			silent = 0
		} else {
			silent++
		}
		hops = append(hops, h)
		raw = append(raw, fmt.Sprintf("%2d  %s", ttl, strings.Join(cols, "  ")))
		if reached {
			break
		}
		if silent >= giveUp {
			raw = append(raw, fmt.Sprintf("(interrompido: %d saltos seguidos sem resposta)", silent))
			break
		}
	}
	return trimSilentTail(hops), strings.Join(raw, "\n")
}

func runPing(host string, count int) *Ping {
	dst := net.ParseIP(host).To4()
	var rtts []float64
	for i := 0; i < count; i++ {
		start := time.Now()
		if dst != nil {
			if res, ok := icmpEcho(dst, 128, time.Second); ok && res.status == ipSuccess {
				rtts = append(rtts, res.rtt)
			}
		}
		time.Sleep(200*time.Millisecond - time.Since(start))
	}
	return pingStats(rtts, count)
}

func pingLoop(ctx context.Context, ip string, emit func(rtt *float64)) error {
	dst := net.ParseIP(ip).To4()
	if dst == nil {
		return fmt.Errorf("só IPv4: %s", ip)
	}
	for ctx.Err() == nil {
		start := time.Now()
		if res, ok := icmpEcho(dst, 128, time.Second); ok && res.status == ipSuccess {
			v := res.rtt
			emit(&v)
		} else {
			emit(nil)
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second - time.Since(start)):
		}
	}
	return nil
}
