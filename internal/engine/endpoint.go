package engine

import (
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

var hostnameLabel = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

func parseEndpoint(text string) any {
	host := text
	var port any
	bracketed := strings.HasPrefix(text, "[")
	switch {
	case bracketed && strings.HasSuffix(text, "]"):
		host = text[1 : len(text)-1]
	case bracketed || strings.Count(text, ":") == 1:
		hostText, portText, err := net.SplitHostPort(text)
		if err != nil {
			return nil
		}
		n, err := strconv.ParseUint(portText, 10, 16)
		if err != nil {
			return nil
		}
		host, port = hostText, int(n)
	}
	kind := "hostname"
	if addr, err := netip.ParseAddr(host); err == nil {
		switch {
		case addr.Zone() != "":
			return nil
		case addr.Is4():
			if bracketed {
				return nil
			}
			kind = "ipv4"
		default:
			kind = "ipv6"
		}
	} else if bracketed || !validHostname(host) {
		return nil
	}
	return map[string]any{"kind": kind, "host": host, "port": port}
}

func validHostname(host string) bool {
	name := strings.TrimSuffix(host, ".")
	if len(name) == 0 || len(name) > 253 {
		return false
	}
	// 点分数字容易与 IPv4 混淆，须由上面的地址解析器严格校验。
	if strings.Contains(name, ".") && strings.Trim(name, "0123456789.") == "" {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if !hostnameLabel.MatchString(label) {
			return false
		}
	}
	return true
}
