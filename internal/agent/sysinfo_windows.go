//go:build windows

package agent

import (
	"math"
	"net"
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/oasis-ops/oasis/pkg/protocol"
)

var (
	modKernel32              = syscall.NewLazyDLL("kernel32.dll")
	procGetTickCount64       = modKernel32.NewProc("GetTickCount64")
	procGetSystemTimes       = modKernel32.NewProc("GetSystemTimes")
	procGlobalMemoryStatusEx = modKernel32.NewProc("GlobalMemoryStatusEx")
)

type winFiletime struct {
	LowDateTime  uint32
	HighDateTime uint32
}

func (f winFiletime) uint64() uint64 {
	return uint64(f.HighDateTime)<<32 | uint64(f.LowDateTime)
}

type winMemoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

type winSysCollector struct {
	bootID string
	mu     sync.Mutex

	hasCPU   bool
	prevIdle uint64
	prevTot  uint64

	hasLoad bool
	loadAt  time.Time
	load1   float64
	load5   float64
	load15  float64
}

func newSysCollector() SysCollector {
	c := &winSysCollector{bootID: "non-linux-boot"}
	if idle, tot, ok := sampleWinSystemTimes(); ok {
		c.hasCPU = true
		c.prevIdle = idle
		c.prevTot = tot
	}
	return c
}

func (c *winSysCollector) BootID() string { return c.bootID }

func (c *winSysCollector) UptimeSec() float64 {
	if r, _, _ := procGetTickCount64.Call(); r != 0 {
		return float64(uint64(r)) / 1000.0
	}
	return 0
}

func sampleWinSystemTimes() (idle, total uint64, ok bool) {
	var ftIdle, ftKernel, ftUser winFiletime
	r, _, _ := procGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&ftIdle)),
		uintptr(unsafe.Pointer(&ftKernel)),
		uintptr(unsafe.Pointer(&ftUser)),
	)
	if r == 0 {
		return 0, 0, false
	}
	// On Windows, kernelTime includes idleTime.
	return ftIdle.uint64(), ftKernel.uint64() + ftUser.uint64(), true
}

func sampleWinMemory() (total, used uint64, ok bool) {
	var ms winMemoryStatusEx
	ms.Length = uint32(unsafe.Sizeof(ms))
	r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms)))
	if r == 0 || ms.TotalPhys == 0 {
		return 0, 0, false
	}
	if ms.AvailPhys > ms.TotalPhys {
		return ms.TotalPhys, 0, true
	}
	return ms.TotalPhys, ms.TotalPhys - ms.AvailPhys, true
}

func listWinIPv4Addresses() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var addrs []string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		ifAddrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range ifAddrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() {
				continue
			}
			addrs = append(addrs, v4.String())
		}
	}
	return addrs
}

func roundTo(v float64, decimals int) float64 {
	p := math.Pow(10, float64(decimals))
	return math.Round(v*p) / p
}

func (c *winSysCollector) Hardware() *protocol.HardwareInfo {
	host, _ := os.Hostname()
	hw := &protocol.HardwareInfo{
		Hostname: host,
		OS:       "Windows",
		Arch:     runtime.GOARCH,
		CPU:      &protocol.CPUInfo{LogicalCPUs: runtime.NumCPU()},
	}
	if total, _, ok := sampleWinMemory(); ok {
		hw.MemoryB = &total
	}
	return hw
}

func processPGID(_ int) int { return 0 }

func (c *winSysCollector) Collect() protocol.SystemMetrics {
	ncpu := runtime.NumCPU()
	m := protocol.SystemMetrics{
		LogicalCPUs: ncpu,
		Addresses:   listWinIPv4Addresses(),
	}
	if up := c.UptimeSec(); up > 0 {
		m.UptimeSec = &up
	}
	if total, used, ok := sampleWinMemory(); ok {
		m.MemoryTotalB = &total
		m.MemoryUsedB = &used
	}

	now := time.Now()
	if idle, tot, ok := sampleWinSystemTimes(); ok {
		c.mu.Lock()
		if c.hasCPU && tot > c.prevTot {
			dTot := float64(tot - c.prevTot)
			dIdle := float64(0)
			if idle > c.prevIdle {
				dIdle = float64(idle - c.prevIdle)
			}
			pct := (1.0 - dIdle/dTot) * 100.0
			if pct < 0 {
				pct = 0
			} else if pct > 100 {
				pct = 100
			}
			pct = roundTo(pct, 1)
			m.CPUPct = &pct

			inst := (pct / 100.0) * float64(ncpu)
			if !c.hasLoad {
				c.load1, c.load5, c.load15 = inst, inst, inst
				c.hasLoad = true
			} else {
				dt := now.Sub(c.loadAt).Seconds()
				if dt < 0 {
					dt = 0
				}
				c.load1 += (inst - c.load1) * (1.0 - math.Exp(-dt/60.0))
				c.load5 += (inst - c.load5) * (1.0 - math.Exp(-dt/300.0))
				c.load15 += (inst - c.load15) * (1.0 - math.Exp(-dt/900.0))
			}
			c.loadAt = now
			m.Load = []float64{
				roundTo(c.load1, 2),
				roundTo(c.load5, 2),
				roundTo(c.load15, 2),
			}
		}
		c.hasCPU = true
		c.prevIdle = idle
		c.prevTot = tot
		c.mu.Unlock()
	}
	return m
}
