package validator

import (
	"net"
	"strconv"
	"strings"
)

func ValidHostnamePort(s string) bool {
	return validAddress(s, false)
}

func ValidListenAddress(s string) bool { return validAddress(s, true) }

func validAddress(s string, listen bool) bool {
	host, port, err := net.SplitHostPort(s)
	if err != nil || (!listen && host == "") || strings.ContainsAny(host, "/\\?#@ \r\n\t") {
		return false
	}
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && (n > 0 || listen)
}
