package harness

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Usage is a process's resource consumption so far.
type Usage struct {
	PeakRSSMiB float64
	CPUSeconds float64
}

// Usage reads a component's figures from /proc.
func (s *Stack) Usage(name string) (Usage, error) {
	s.mu.Lock()
	cmd := s.procs[name]
	s.mu.Unlock()
	if cmd == nil {
		return Usage{}, fmt.Errorf("%s is not running", name)
	}
	var out Usage
	status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", cmd.Process.Pid))
	if err != nil {
		return out, err
	}
	for _, line := range strings.Split(string(status), "\n") {
		if fields := strings.Fields(line); len(fields) >= 2 && fields[0] == "VmHWM:" {
			kib, _ := strconv.ParseFloat(fields[1], 64)
			out.PeakRSSMiB = kib / 1024
		}
	}
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", cmd.Process.Pid))
	if err != nil {
		return out, err
	}
	// Fields after the command name; utime and stime are the 14th and 15th.
	fields := strings.Fields(string(stat)[strings.LastIndexByte(string(stat), ')')+2:])
	user, _ := strconv.ParseFloat(fields[11], 64)
	system, _ := strconv.ParseFloat(fields[12], 64)
	out.CPUSeconds = (user + system) / 100 // USER_HZ
	return out, nil
}
