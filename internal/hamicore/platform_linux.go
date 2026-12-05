//go:build linux

package hamicore

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func readCoreHostInfo() (coreHostInfo, error) {
	host := coreHostInfo{MemorySource: "/proc/meminfo MemTotal"}
	kernel, kernelErr := os.ReadFile("/proc/sys/kernel/osrelease")
	if kernelErr == nil {
		host.Kernel = strings.TrimSpace(string(kernel))
	}
	memoryKiB, memoryErr := readCoreMeminfoKiB("MemTotal")
	if memoryErr == nil {
		host.TotalMemoryBytes = memoryKiB * 1024
	}
	if kernelErr != nil && memoryErr != nil {
		return host, fmt.Errorf("read kernel release: %v; read physical memory: %w", kernelErr, memoryErr)
	}
	if kernelErr != nil {
		return host, fmt.Errorf("read kernel release: %w", kernelErr)
	}
	if memoryErr != nil {
		return host, fmt.Errorf("read physical memory: %w", memoryErr)
	}
	return host, nil
}

func readCoreProcessCPUSeconds() (float64, error) {
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		return 0, fmt.Errorf("getrusage process CPU time: %w", err)
	}
	user := float64(usage.Utime.Sec) + float64(usage.Utime.Usec)/1_000_000
	system := float64(usage.Stime.Sec) + float64(usage.Stime.Usec)/1_000_000
	return user + system, nil
}

func readCoreProcessRSSBytes() (uint64, error) {
	data, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0, fmt.Errorf("read /proc/self/statm: %w", err)
	}
	fields := strings.Fields(string(data))
	if len(fields) < 2 {
		return 0, fmt.Errorf("/proc/self/statm returned %d fields; expected at least two", len(fields))
	}
	residentPages, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse resident pages %q: %w", fields[1], err)
	}
	return residentPages * uint64(os.Getpagesize()), nil
}

func readCoreProcessPhysicalFootprint(_ context.Context, pid int) (uint64, error) {
	if pid <= 0 {
		return 0, errors.New("process footprint PID is invalid")
	}
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "smaps_rollup"))
	if err != nil {
		return 0, fmt.Errorf("read process proportional set size: %w", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[0] != "Pss:" || fields[2] != "kB" {
			continue
		}
		kib, parseErr := strconv.ParseUint(fields[1], 10, 64)
		if parseErr != nil || kib > ^uint64(0)/1024 {
			return 0, fmt.Errorf("parse process PSS %q", fields[1])
		}
		return kib * 1024, nil
	}
	return 0, errors.New("smaps_rollup omitted Pss")
}

func readManagedProcessExecutable(pid int, _ string) (string, error) {
	if pid <= 0 {
		return "", errors.New("managed process PID is invalid")
	}
	executable, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "exe"))
	if err != nil {
		return "", fmt.Errorf("read /proc/%d/exe: %w", pid, err)
	}
	return executable, nil
}

func readCorePlatformSnapshot(_ context.Context, includeStatic bool) (corePlatformSnapshot, error) {
	snapshot := corePlatformSnapshot{}
	physicalCPUs, err := readCoreLinuxPhysicalCPUCount()
	snapshot.Measurements = append(snapshot.Measurements, corePlatformReading("physical_cpus", "count", "/proc/cpuinfo physical/core identifiers", uint64(physicalCPUs), err))
	processes, threads, processErr, threadErr := readCoreLinuxProcessCounts()
	snapshot.Measurements = append(snapshot.Measurements,
		corePlatformReading("processes", "count", "/proc process directories; identifiers discarded", uint64(processes), processErr),
		corePlatformReading("threads", "count", "/proc task directories; identifiers discarded", uint64(threads), threadErr),
	)
	availableKiB, err := readCoreMeminfoKiB("MemAvailable")
	snapshot.Measurements = append(snapshot.Measurements, corePlatformReading("memory_available_bytes", "bytes", "/proc/meminfo MemAvailable", availableKiB*1024, err))

	interfaces, err := net.Interfaces()
	if err != nil {
		snapshot.Measurements = append(snapshot.Measurements, corePlatformReading("network_interfaces", "count", "net.Interfaces", 0, err))
		snapshot.Measurements = append(snapshot.Measurements, corePlatformReading("network_interfaces_up", "count", "net.Interfaces", 0, err))
	} else {
		var up uint64
		for _, iface := range interfaces {
			if iface.Flags&net.FlagUp != 0 && iface.Flags&net.FlagLoopback == 0 {
				up++
			}
		}
		snapshot.Measurements = append(snapshot.Measurements,
			corePlatformReading("network_interfaces", "count", "net.Interfaces; names and addresses discarded", uint64(len(interfaces)), nil),
			corePlatformReading("network_interfaces_up", "count", "net.Interfaces; excludes loopback", up, nil),
		)
	}
	networkInterfaces, interfaceErr := readCoreLinuxNetworkInterfaceCounters()
	received, sent, counterErr := sumCoreNetworkCounters(networkInterfaces)
	if interfaceErr != nil {
		counterErr = interfaceErr
	}
	snapshot.NetworkInterfaces = networkInterfaces
	snapshot.NetworkCountersAt = time.Now().UTC()
	snapshot.Measurements = append(snapshot.Measurements,
		corePlatformReading("network_receive_bytes", "bytes", "/proc/net/dev; interface names discarded", received, counterErr),
		corePlatformReading("network_transmit_bytes", "bytes", "/proc/net/dev; interface names discarded", sent, counterErr),
	)

	var stat syscall.Statfs_t
	if err := syscall.Statfs(".", &stat); err != nil {
		snapshot.Measurements = append(snapshot.Measurements,
			corePlatformReading("storage_total_bytes", "bytes", "statfs current working filesystem", 0, err),
			corePlatformReading("storage_available_bytes", "bytes", "statfs current working filesystem", 0, err),
		)
	} else {
		blockSize := uint64(stat.Bsize)
		snapshot.Measurements = append(snapshot.Measurements,
			corePlatformReading("storage_total_bytes", "bytes", "statfs current working filesystem", uint64(stat.Blocks)*blockSize, nil),
			corePlatformReading("storage_available_bytes", "bytes", "statfs current working filesystem", uint64(stat.Bavail)*blockSize, nil),
		)
	}

	swapTotalKiB, totalErr := readCoreMeminfoKiB("SwapTotal")
	swapFreeKiB, freeErr := readCoreMeminfoKiB("SwapFree")
	var swapUsedBytes, swapFreeBytes uint64
	var swapErr error
	if totalErr == nil && freeErr == nil && swapFreeKiB <= swapTotalKiB {
		swapUsedBytes = (swapTotalKiB - swapFreeKiB) * 1024
		swapFreeBytes = swapFreeKiB * 1024
	} else if totalErr != nil || freeErr != nil {
		swapErr = errors.Join(totalErr, freeErr)
	} else {
		swapErr = fmt.Errorf("SwapFree exceeds SwapTotal")
	}
	if swapErr != nil {
		snapshot.Measurements = append(snapshot.Measurements,
			corePlatformReading("swap_used_bytes", "bytes", "/proc/meminfo", 0, swapErr),
			corePlatformReading("swap_free_bytes", "bytes", "/proc/meminfo", 0, swapErr),
		)
	} else {
		snapshot.Measurements = append(snapshot.Measurements,
			corePlatformReading("swap_used_bytes", "bytes", "/proc/meminfo", swapUsedBytes, nil),
			corePlatformReading("swap_free_bytes", "bytes", "/proc/meminfo", swapFreeBytes, nil),
		)
	}
	if includeStatic {
		snapshot.Capabilities = readCoreLinuxHardwareCapabilities()
	} else {
		snapshot.Capabilities = coreStaticCapabilitiesNotProbed()
	}
	snapshot.Capabilities = append(snapshot.Capabilities,
		coreCapability{Name: "gpu_driver_mapping", Status: "not_probed", Source: "/sys/class/drm", Detail: "Driver identifiers are deliberately not persisted."},
		coreCapability{Name: "network_driver_mapping", Status: "not_probed", Source: "net.Interfaces", Detail: "Interface names, addresses, and driver identifiers are not collected."},
	)
	return snapshot, nil
}

func readCoreMeminfoKiB(key string) (uint64, error) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, fmt.Errorf("read /proc/meminfo: %w", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		name, value, found := strings.Cut(line, ":")
		if !found || strings.TrimSpace(name) != key {
			continue
		}
		fields := strings.Fields(value)
		if len(fields) == 0 || (len(fields) > 1 && fields[1] != "kB") {
			return 0, fmt.Errorf("parse /proc/meminfo %s units", key)
		}
		parsed, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			return 0, fmt.Errorf("parse /proc/meminfo %s: %w", key, err)
		}
		return parsed, nil
	}
	return 0, fmt.Errorf("/proc/meminfo has no %s field", key)
}

func corePlatformReading(name, unit, source string, value uint64, err error) coreReading {
	reading := coreReading{
		Name: name, Unit: unit, Source: source, Confidence: 0.95,
	}
	if err != nil {
		reading.Status = coreErrorStatus(err)
		reading.Reason = err.Error()
		return reading
	}
	reading.Value = float64(value)
	reading.Status = "available"
	return reading
}

func readCoreLinuxPhysicalCPUCount() (int, error) {
	data, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return 0, fmt.Errorf("read /proc/cpuinfo CPU topology: %w", err)
	}
	cores := make(map[string]struct{})
	physicalID, coreID := "", ""
	flush := func() {
		if physicalID != "" && coreID != "" {
			cores[physicalID+":"+coreID] = struct{}{}
		}
		physicalID, coreID = "", ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, found := strings.Cut(line, ":")
		if !found {
			if strings.TrimSpace(line) == "" {
				flush()
			}
			continue
		}
		switch strings.TrimSpace(key) {
		case "physical id":
			physicalID = strings.TrimSpace(value)
		case "core id":
			coreID = strings.TrimSpace(value)
		}
	}
	flush()
	if len(cores) == 0 {
		return 0, fmt.Errorf("/proc/cpuinfo did not expose physical/core identifiers")
	}
	return len(cores), nil
}

func readCoreLinuxProcessCounts() (int, int, error, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		wrapped := fmt.Errorf("read /proc process directories: %w", err)
		return 0, 0, wrapped, wrapped
	}
	processCount, threadCount, unreadableTasks := 0, 0, 0
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil || !entry.IsDir() {
			continue
		}
		processCount++
		tasks, err := os.ReadDir(filepath.Join("/proc", entry.Name(), "task"))
		if err != nil {
			unreadableTasks++
			continue
		}
		threadCount += len(tasks)
	}
	var threadErr error
	if unreadableTasks > 0 {
		threadErr = fmt.Errorf("thread count is partial; %d process task directories were inaccessible or exited during sampling", unreadableTasks)
	}
	return processCount, threadCount, nil, threadErr
}

func readCoreLinuxNetworkCounters() (uint64, uint64, error) {
	data, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return 0, 0, fmt.Errorf("read /proc/net/dev: %w", err)
	}
	interfaces, err := parseCoreLinuxNetworkInterfaceCounters(string(data))
	if err != nil {
		return 0, 0, err
	}
	return sumCoreNetworkCounters(interfaces)
}

func readCoreLinuxNetworkInterfaceCounters() ([]coreNetworkInterfaceCounter, error) {
	data, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return nil, fmt.Errorf("read /proc/net/dev: %w", err)
	}
	return parseCoreLinuxNetworkInterfaceCounters(string(data))
}

func readCoreLinuxHardwareCapabilities() []coreCapability {
	entries, err := os.ReadDir("/sys/class/drm")
	if err != nil {
		status := coreErrorStatus(err)
		return []coreCapability{
			{Name: "gpu_inventory", Status: status, Source: "/sys/class/drm", Detail: "DRM inventory could not be read."},
			{Name: "display_inventory", Status: status, Source: "/sys/class/drm", Detail: "DRM inventory could not be read."},
		}
	}
	gpuCount, connectedDisplays := 0, 0
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, "card") && !strings.Contains(name, "-") {
			if _, err := strconv.Atoi(strings.TrimPrefix(name, "card")); err == nil {
				gpuCount++
			}
		}
		if strings.Contains(name, "-") {
			status, err := os.ReadFile(filepath.Join("/sys/class/drm", name, "status"))
			if err == nil && strings.TrimSpace(string(status)) == "connected" {
				connectedDisplays++
			}
		}
	}
	gpuStatus, gpuDetail := "unavailable", "No DRM GPU entries were reported."
	if gpuCount > 0 {
		gpuStatus = "available"
		gpuDetail = fmt.Sprintf("%d DRM GPU entry/entries; names and identifiers withheld", gpuCount)
	}
	displayStatus, displayDetail := "unavailable", "No connected DRM displays were reported."
	if connectedDisplays > 0 {
		displayStatus = "available"
		displayDetail = fmt.Sprintf("%d connected display connector(s); names withheld", connectedDisplays)
	}
	return []coreCapability{
		{Name: "gpu_inventory", Status: gpuStatus, Source: "/sys/class/drm", Detail: gpuDetail},
		{Name: "display_inventory", Status: displayStatus, Source: "/sys/class/drm", Detail: displayDetail},
		{Name: "metal_family_support", Status: "unavailable", Source: "Linux platform", Detail: "Metal is not a Linux graphics API."},
	}
}

func coreStaticCapabilitiesNotProbed() []coreCapability {
	return []coreCapability{
		{Name: "gpu_inventory", Status: "not_probed", Source: "/sys/class/drm"},
		{Name: "display_inventory", Status: "not_probed", Source: "/sys/class/drm"},
		{Name: "metal_family_support", Status: "not_probed", Source: "Linux platform"},
	}
}

// runCoreGPUProbe is deliberately non-invasive on Linux until a supported
// compute backend can be selected and verified. GPU inventory remains a
// separate read-only capability observation; this command does not infer
// compute support from the presence of a DRM device.
func runCoreGPUProbe(context.Context) (coreGPUProbeResult, error) {
	return coreGPUProbeResult{
		Status:    "unavailable",
		Interface: "Linux GPU compute",
		Detail:    "No Linux GPU compute backend is implemented; inventory is observational only and no compute workload was attempted.",
	}, nil
}
