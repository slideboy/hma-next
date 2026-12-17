//go:build linux

package agent

import (
	"bufio"
	"bytes"
	"math"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type metricsReport struct {
	CPUPercent    *float64       `json:"cpu_percent,omitempty"`
	MemoryPercent *float64       `json:"memory_percent,omitempty"`
	DiskPercent   *float64       `json:"disk_percent,omitempty"`
	Network       *networkReport `json:"network,omitempty"`
}

type networkReport struct {
	Interface   string `json:"interface"`
	ReceiveBps  int64  `json:"receive_bps"`
	TransmitBps int64  `json:"transmit_bps"`
}

type cpuCounters struct {
	values [8]uint64
	count  int
}

type networkCounters struct {
	iface string
	rx    uint64
	tx    uint64
	at    time.Time
}

// State is held only in the Client. The first CPU/network sample is unknown;
// a previous reading is never reused after an invalid sample or interface change.
type metricsSampler struct {
	cpu        cpuCounters
	hasCPU     bool
	network    networkCounters
	hasNetwork bool
}

func parseCPUCounters(data []byte) (cpuCounters, bool) {
	fields := strings.Fields(string(bytes.SplitN(data, []byte{'\n'}, 2)[0]))
	if len(fields) < 5 || fields[0] != "cpu" {
		return cpuCounters{}, false
	}
	var result cpuCounters
	result.count = len(fields) - 1
	if result.count > len(result.values) {
		result.count = len(result.values) // guest time is already in user time
	}
	for i := 0; i < result.count; i++ {
		value, err := strconv.ParseUint(fields[i+1], 10, 64)
		if err != nil {
			return cpuCounters{}, false
		}
		result.values[i] = value
	}
	return result, true
}

func cpuUsage(previous, current cpuCounters) *float64 {
	if previous.count < 4 || previous.count != current.count {
		return nil
	}
	var total, idle uint64
	for i := 0; i < current.count; i++ {
		if current.values[i] < previous.values[i] {
			return nil
		}
		delta := current.values[i] - previous.values[i]
		if delta > ^uint64(0)-total {
			return nil
		}
		total += delta
		if i == 3 || i == 4 { // idle and iowait
			idle += delta
		}
	}
	if total == 0 || idle > total {
		return nil
	}
	percent := 100 * float64(total-idle) / float64(total)
	return &percent
}

func memoryUsage(data []byte) *float64 {
	var total, available uint64
	var foundTotal, foundAvailable bool
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[2] != "kB" {
			continue
		}
		value, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			total, foundTotal = value, true
		case "MemAvailable:":
			available, foundAvailable = value, true
		}
	}
	if !foundTotal || !foundAvailable || total == 0 || available > total {
		return nil
	}
	percent := 100 * float64(total-available) / float64(total)
	return &percent
}

func rootDiskUsage(stat syscall.Statfs_t) *float64 {
	if stat.Bfree > stat.Blocks || stat.Bavail > stat.Bfree {
		return nil
	}
	used := stat.Blocks - stat.Bfree
	if stat.Bavail > ^uint64(0)-used {
		return nil
	}
	accessible := used + stat.Bavail // exclude blocks reserved for root
	if accessible == 0 {
		return nil
	}
	percent := 100 * float64(used) / float64(accessible)
	return &percent
}

func validInterfaceName(value string) bool {
	if len(value) == 0 || len(value) > 32 {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			(i > 0 && (c == '_' || c == '.' || c == ':' || c == '-')) {
			continue
		}
		return false
	}
	return true
}

func defaultIPv4Interface(data []byte) string {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	var selected string
	var best uint64
	var ambiguous bool
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 8 || !validInterfaceName(fields[0]) ||
			!strings.EqualFold(fields[1], "00000000") || !strings.EqualFold(fields[7], "00000000") {
			continue
		}
		flags, errFlags := strconv.ParseUint(fields[3], 16, 64)
		metric, errMetric := strconv.ParseUint(fields[6], 10, 64)
		if errFlags != nil || errMetric != nil || flags&1 == 0 || flags&0x200 != 0 {
			continue
		}
		if selected == "" || metric < best {
			selected, best, ambiguous = fields[0], metric, false
		} else if metric == best && selected != fields[0] {
			ambiguous = true
		}
	}
	if scanner.Err() != nil || ambiguous {
		return ""
	}
	return selected
}

func networkByteCounters(data []byte, iface string) (rx, tx uint64, ok bool) {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		name, counters, found := strings.Cut(scanner.Text(), ":")
		if !found || strings.TrimSpace(name) != iface {
			continue
		}
		fields := strings.Fields(counters)
		if len(fields) < 16 {
			return 0, 0, false
		}
		incoming, errRx := strconv.ParseUint(fields[0], 10, 64)
		outgoing, errTx := strconv.ParseUint(fields[8], 10, 64)
		return incoming, outgoing, errRx == nil && errTx == nil
	}
	return 0, 0, false
}

func networkRate(delta uint64, seconds float64) (int64, bool) {
	if seconds < 1 || seconds > 60 {
		return 0, false
	}
	rate := math.Round(float64(delta) / seconds)
	if math.IsNaN(rate) || math.IsInf(rate, 0) || rate > 1000000000000 {
		return 0, false
	}
	return int64(rate), true
}

func (s *metricsSampler) collectLinux() metricsReport {
	return s.collect(readSystemFile, syscall.Statfs, time.Now())
}

// Every source is independent. Failed or reset counters invalidate only their
// measurement; they never block the authenticated heartbeat.
func (s *metricsSampler) collect(read func(string) ([]byte, error), statfs func(string, *syscall.Statfs_t) error, now time.Time) metricsReport {
	var result metricsReport
	if data, err := read("/proc/stat"); err == nil {
		if current, ok := parseCPUCounters(data); ok {
			if s.hasCPU {
				result.CPUPercent = cpuUsage(s.cpu, current)
			}
			s.cpu, s.hasCPU = current, true
		} else {
			s.hasCPU = false
		}
	} else {
		s.hasCPU = false
	}
	if data, err := read("/proc/meminfo"); err == nil {
		result.MemoryPercent = memoryUsage(data)
	}
	var disk syscall.Statfs_t
	if statfs("/", &disk) == nil {
		result.DiskPercent = rootDiskUsage(disk)
	}
	iface := ""
	if data, err := read("/proc/net/route"); err == nil {
		iface = defaultIPv4Interface(data)
	}
	if iface == "" {
		s.hasNetwork = false
		return result
	}
	data, err := read("/proc/net/dev")
	if err != nil {
		s.hasNetwork = false
		return result
	}
	rx, tx, ok := networkByteCounters(data, iface)
	if !ok {
		s.hasNetwork = false
		return result
	}
	if s.hasNetwork && s.network.iface == iface && rx >= s.network.rx && tx >= s.network.tx {
		seconds := now.Sub(s.network.at).Seconds()
		rxBps, rxOK := networkRate(rx-s.network.rx, seconds)
		txBps, txOK := networkRate(tx-s.network.tx, seconds)
		if rxOK && txOK {
			result.Network = &networkReport{Interface: iface, ReceiveBps: rxBps, TransmitBps: txBps}
		}
	}
	s.network = networkCounters{iface: iface, rx: rx, tx: tx, at: now}
	s.hasNetwork = true
	return result
}
