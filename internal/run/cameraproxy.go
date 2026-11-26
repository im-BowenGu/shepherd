package run

// RECOVERY NOTE (deployed appliance, dirty revision 6c0b1d6):
// This file is reconstructed from the stripped Go 1.26.7 binary at
// /opt/shepherd/bin/shepherd. GoReSym addresses (VA, non-PIE image):
//
//	0x2ad330-0x2ad580  reapStaleCameraProxies
//	0x2ad580-0x2ad5e0  reapStaleCameraProxies.Printf.func1 (inlined log.Printf closure)
//	0x2ad5e0-0x2ad730  visiondRunning
//	0x2ad730-0x2ad820  WaitForVisiond
//
// The implementation below follows the disassembly instruction-by-instruction.
// Confidence: high for control flow, constants and strings; the exact source
// spelling of the file-format constants is an approximation (see comments).

import (
	"encoding/binary"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	// /dev/shm/rbc_dets is an mmap-backed file written by the rbc-visiond
	// sidecar. The appliance checks a 40-byte header. The magic read at
	// offset 0 is the immediate 0x52424344 ("DCBR" as little-endian bytes);
	// the word at offset 8 is a nonzero counter once visiond is publishing.
	detsPath       = "/dev/shm/rbc_dets"
	detsMinHeader  = 40
	detsMagic      = uint32(0x52424344)
	detsCounterOff = 8

	ipaProxyName = "raspberrypi_ipa_proxy"
	visiondName  = "visiond"
)

// WaitForVisiond waits up to timeout for the vision sidecar's detection file
// to look live. It reports true as soon as the file has a valid header and a
// nonzero publication counter, false when the timeout expires first.
//
// Disassembly (0x2ad730): time.Now().Add(timeout); 100ms polling loop;
// os.ReadFile("/dev/shm/rbc_dets"); require len >= 0x28, LE uint32 at [0] ==
// 0x52424344 and LE uint32 at [8] != 0; time.Now().After(deadline) ends the
// wait. No other side effects.
func WaitForVisiond(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		data, err := os.ReadFile(detsPath)
		if err == nil && len(data) >= detsMinHeader &&
			binary.LittleEndian.Uint32(data[0:4]) == detsMagic &&
			binary.LittleEndian.Uint32(data[detsCounterOff:detsCounterOff+4]) != 0 {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// visiondRunning reports whether any /proc/<pid>/cmdline starts with a
// basename containing "visiond". The baseline disassembly reads every /proc
// entry (it does not parse the directory names as PIDs, and does not exclude
// shepherd itself); empty cmdlines and unreadable entries are skipped.
func visiondRunning() bool {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false
	}
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err != nil || len(data) == 0 {
			continue
		}
		s := string(data)
		nul := strings.IndexByte(s, 0)
		// /proc/<pid>/cmdline is NUL terminated for live processes. The
		// deployed binary slices at the NUL without guarding nul == -1
		// (runtime.panicBounds is present in the function), so keep that
		// behaviour rather than inventing a fallback.
		arg0 := filepath.Base(string(data[:nul]))
		if strings.Contains(arg0, visiondName) {
			return true
		}
	}
	return false
}

// reapStaleCameraProxies kills leftover raspberrypi_ipa_proxy processes from
// a previous shepherd run. A live rbc-visiond sidecar owns the camera in that
// case, so killing the helper would be wrong; the check is skipped entirely
// when visiondRunning() is true.
//
// For every /proc/<pid>: parse pid, skip our own pid, read cmdline, take the
// basename of the first NUL-terminated argument, and if it contains
// "raspberrypi_ipa_proxy" SIGKILL it and log:
//
//	camera: killed stale %s (pid %d) from a previous run
//
// Non-numeric directory names, unreadable/empty cmdlines and failed kills are
// silently ignored.
func reapStaleCameraProxies() {
	if visiondRunning() {
		return
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	self := os.Getpid()
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid == self {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err != nil || len(data) == 0 {
			continue
		}
		s := string(data)
		nul := strings.IndexByte(s, 0)
		arg0 := filepath.Base(string(data[:nul]))
		if !strings.Contains(arg0, ipaProxyName) {
			continue
		}
		if err := syscall.Kill(pid, syscall.SIGKILL); err == nil {
			// Faithful to the deployed binary: the %s argument is the matched
			// needle constant, not the basename that was just computed. The
			// disassembly passes a static string header for
			// "raspberrypi_ipa_proxy" (no runtime.convTstring call).
			log.Printf("camera: killed stale %s (pid %d) from a previous run", ipaProxyName, pid)
		}
	}
}
