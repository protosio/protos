package hostinit

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"time"
)

const (
	ntpEpochOffset = 2208988800 // seconds between 1900-01-01 and 1970-01-01
	sntpPacketSize = 48
)

// DefaultSNTPServers lists reliable IPv4/IPv6 anycast and DNS NTP servers queried in order.
// Numeric Cloudflare/Google anycast addresses come first so boot sync succeeds even without DNS.
var DefaultSNTPServers = []string{
	"162.159.200.1:123",     // Cloudflare Anycast IPv4 NTP
	"216.239.35.0:123",      // Google Public IPv4 NTP
	"[2606:4700:f1::1]:123", // Cloudflare Anycast IPv6 NTP
	"time.cloudflare.com:123",
	"pool.ntp.org:123",
}

// SNTPResult captures a validated RFC 4330 SNTPv4 measurement.
type SNTPResult struct {
	Server  string
	Stratum uint8
	Offset  time.Duration // add to local clock to reach server time
	RTT     time.Duration
	Now     time.Time
}

// QuerySNTP performs a single RFC 4330 SNTPv4 exchange against serverAddr (host:port).
func QuerySNTP(ctx context.Context, serverAddr string) (SNTPResult, error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "udp", serverAddr)
	if err != nil {
		return SNTPResult{}, fmt.Errorf("dial %s: %w", serverAddr, err)
	}
	defer conn.Close()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	}

	req := make([]byte, sntpPacketSize)
	req[0] = 0x23 // LI=0, VN=4, Mode=3 (Client)
	t1 := time.Now().UTC()
	t1Sec, t1Frac := timeToNTP(t1)
	binary.BigEndian.PutUint32(req[40:44], t1Sec)
	binary.BigEndian.PutUint32(req[44:48], t1Frac)

	if _, err := conn.Write(req); err != nil {
		return SNTPResult{}, fmt.Errorf("write SNTP request to %s: %w", serverAddr, err)
	}

	resp := make([]byte, sntpPacketSize)
	n, err := conn.Read(resp)
	t4 := time.Now().UTC()
	if err != nil {
		return SNTPResult{}, fmt.Errorf("read SNTP response from %s: %w", serverAddr, err)
	}
	if n < sntpPacketSize {
		return SNTPResult{}, fmt.Errorf("short SNTP response from %s (%d bytes)", serverAddr, n)
	}

	return parseSNTPResponse(serverAddr, resp, t1, t1Sec, t1Frac, t4)
}

func parseSNTPResponse(serverAddr string, resp []byte, t1 time.Time, origSec, origFrac uint32, t4 time.Time) (SNTPResult, error) {
	li := (resp[0] >> 6) & 0x3
	mode := resp[0] & 0x7
	stratum := resp[1]

	if li == 3 {
		return SNTPResult{}, fmt.Errorf("SNTP server %s reports unsynchronized clock (LI=3)", serverAddr)
	}
	if mode != 4 && mode != 5 {
		return SNTPResult{}, fmt.Errorf("unexpected SNTP mode %d from %s", mode, serverAddr)
	}
	if stratum == 0 || stratum >= 16 {
		return SNTPResult{}, fmt.Errorf("invalid SNTP stratum %d from %s", stratum, serverAddr)
	}
	gotOrigSec := binary.BigEndian.Uint32(resp[24:28])
	gotOrigFrac := binary.BigEndian.Uint32(resp[28:32])
	if gotOrigSec != origSec || gotOrigFrac != origFrac {
		return SNTPResult{}, fmt.Errorf("SNTP originate timestamp mismatch from %s", serverAddr)
	}

	t2 := ntpToTime(binary.BigEndian.Uint32(resp[32:36]), binary.BigEndian.Uint32(resp[36:40]))
	t3 := ntpToTime(binary.BigEndian.Uint32(resp[40:44]), binary.BigEndian.Uint32(resp[44:48]))

	offset := (t2.Sub(t1) + t3.Sub(t4)) / 2
	rtt := t4.Sub(t1) - t3.Sub(t2)
	if rtt < 0 {
		rtt = 0
	}
	return SNTPResult{
		Server:  serverAddr,
		Stratum: stratum,
		Offset:  offset,
		RTT:     rtt,
		Now:     t4.Add(offset),
	}, nil
}

func timeToNTP(t time.Time) (sec uint32, frac uint32) {
	uSec := t.Unix()
	sec = uint32(uSec + ntpEpochOffset)
	// Convert nanoseconds [0, 1e9) to 32-bit fractional seconds: (nsec << 32) / 1e9.
	frac = uint32((uint64(t.Nanosecond()) << 32) / 1_000_000_000)
	return sec, frac
}

func ntpToTime(sec, frac uint32) time.Time {
	unixSec := int64(sec) - ntpEpochOffset
	nsec := int64((uint64(frac) * 1_000_000_000) >> 32)
	return time.Unix(unixSec, nsec).UTC()
}
