//go:build darwin

package hamicore

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func readCoreHostInfo() (coreHostInfo, error) {
	host := coreHostInfo{MemorySource: "sysctl hw.memsize"}
	kernel, kernelErr := syscall.Sysctl("kern.osrelease")
	if kernelErr == nil {
		host.Kernel = strings.TrimSpace(strings.TrimRight(kernel, "\x00"))
	}
	memory, memoryErr := readCoreDarwinSysctlUint64("hw.memsize")
	if memoryErr == nil {
		host.TotalMemoryBytes = memory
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

func readCoreDarwinSysctlUint64(name string) (uint64, error) {
	raw, err := syscall.Sysctl(name)
	if err != nil {
		return 0, err
	}
	if len(raw) == 0 || len(raw) > 8 {
		return 0, fmt.Errorf("sysctl %s returned %d bytes; expected 1 through 8", name, len(raw))
	}
	padded := make([]byte, 8)
	copy(padded, raw)
	return binary.LittleEndian.Uint64(padded), nil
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
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "ps", "-o", "rss=", "-p", strconv.Itoa(os.Getpid())).Output()
	if err != nil {
		return 0, fmt.Errorf("read process RSS with ps: %w", err)
	}
	fields := strings.Fields(string(output))
	if len(fields) != 1 {
		return 0, fmt.Errorf("ps returned %d RSS fields; expected one", len(fields))
	}
	residentKiB, err := strconv.ParseUint(fields[0], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse ps RSS %q: %w", fields[0], err)
	}
	return residentKiB * 1024, nil
}

func readManagedProcessExecutable(pid int, processCommand string) (string, error) {
	if pid <= 0 {
		return "", errors.New("managed process PID is invalid")
	}
	if strings.TrimSpace(processCommand) == "" {
		return "", errors.New("ps omitted the managed process executable")
	}
	return strings.TrimSpace(processCommand), nil
}

func readCorePlatformSnapshot(ctx context.Context, includeStatic bool) (corePlatformSnapshot, error) {
	snapshot := corePlatformSnapshot{}
	appendSysctl := func(metric, key string) {
		value, err := syscall.SysctlUint32(key)
		snapshot.Measurements = append(snapshot.Measurements, corePlatformReading(metric, "count", "sysctl "+key, uint64(value), err))
	}
	appendSysctl("physical_cpus", "hw.physicalcpu")
	appendSysctl("memory_pressure_level", "kern.memorystatus_vm_pressure_level")
	processes, threads, processErr, threadErr := readCoreDarwinProcessCounts(ctx)
	snapshot.Measurements = append(snapshot.Measurements,
		corePlatformReading("processes", "count", "ps -ax row count; process identifiers discarded", uint64(processes), processErr),
		corePlatformReading("threads", "count", "ps -M -ax row count; process identifiers discarded", uint64(threads), threadErr),
	)
	processSamples, processSampleErr := readCoreDarwinProcessSamples(ctx)
	snapshot.Processes = processSamples
	snapshot.Measurements = append(snapshot.Measurements,
		corePlatformReading("process_inventory", "status", "pgrep discovers Core descendants; ps resource details are queried only for Core and its descendants", 1, processSampleErr),
	)
	appendCoreDarwinCPUMetrics(ctx, &snapshot)
	appendCoreDarwinLoadMetrics(ctx, &snapshot)
	appendCoreDarwinDiskIOMetrics(ctx, &snapshot)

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
	received, sent, err := readCoreDarwinNetworkCounters(ctx)
	snapshot.NetworkCountersAt = time.Now().UTC()
	snapshot.Measurements = append(snapshot.Measurements,
		corePlatformReading("network_receive_bytes", "bytes", "netstat -ibn link-layer counters; interface names and addresses discarded", received, err),
		corePlatformReading("network_transmit_bytes", "bytes", "netstat -ibn link-layer counters; interface names and addresses discarded", sent, err),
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

	swapUsed, swapFree, err := readCoreDarwinSwapBytes()
	if err != nil {
		snapshot.Measurements = append(snapshot.Measurements,
			corePlatformReading("swap_used_bytes", "bytes", "sysctl vm.swapusage", 0, err),
			corePlatformReading("swap_free_bytes", "bytes", "sysctl vm.swapusage", 0, err),
		)
	} else {
		snapshot.Measurements = append(snapshot.Measurements,
			corePlatformReading("swap_used_bytes", "bytes", "sysctl vm.swapusage", swapUsed, nil),
			corePlatformReading("swap_free_bytes", "bytes", "sysctl vm.swapusage", swapFree, nil),
		)
	}
	appendCoreDarwinVMMetrics(ctx, &snapshot)
	if includeStatic {
		snapshot.Capabilities = readCoreDarwinHardwareCapabilities(ctx)
	} else {
		snapshot.Capabilities = coreStaticCapabilitiesNotProbed()
	}
	snapshot.Capabilities = append(snapshot.Capabilities,
		coreCapability{Name: "gpu_driver_mapping", Status: "not_probed", Source: "Hami Core v0", Detail: "GPU vendor/driver identifiers are deliberately not persisted."},
		coreCapability{Name: "network_driver_mapping", Status: "not_probed", Source: "Hami Core v0", Detail: "Interface names, addresses, and driver identifiers are not collected."},
	)
	return snapshot, nil
}

func readCoreDarwinProcessSamples(ctx context.Context) ([]coreProcessSample, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	pids, err := readCoreDarwinProcessTreePIDs(probeCtx, os.Getpid())
	if err != nil {
		return nil, err
	}
	psPath, err := exec.LookPath("ps")
	if err != nil {
		return nil, fmt.Errorf("find ps for Core process resource observations: %w", err)
	}
	pidList := make([]string, len(pids))
	for index, pid := range pids {
		pidList[index] = strconv.Itoa(pid)
	}
	output, err := exec.CommandContext(
		probeCtx, psPath, "-p", strings.Join(pidList, ","),
		"-o", "pid=", "-o", "ppid=", "-o", "uid=", "-o", "%cpu=",
		"-o", "rss=", "-o", "time=", "-o", "lstart=", "-o", "comm=",
	).Output()
	if err != nil {
		return nil, fmt.Errorf("read resource details for Core process tree: %w", err)
	}
	samples, err := parseCoreDarwinProcessList(string(output), os.Getuid(), os.Getpid())
	if err != nil {
		return nil, fmt.Errorf("parse process inventory: %w", err)
	}
	samples = retainCoreProcessSamples(samples)
	const maxFootprintSamples = 16
	measuredFootprints := 0
	for index := range samples {
		process := &samples[index]
		if process.ManagementScope != "core_self" &&
			process.ManagementScope != "current_core_descendant_unregistered" {
			continue
		}
		if process.OwnerScope != "same_user" {
			process.PhysicalFootprintStatus = "inaccessible"
			process.PhysicalFootprintUnavailable = "Core-owned process is not owned by the current user"
			continue
		}
		if measuredFootprints >= maxFootprintSamples {
			process.PhysicalFootprintStatus = "not_collected"
			process.PhysicalFootprintUnavailable = "per-snapshot footprint probe limit reached"
			continue
		}
		measuredFootprints++
		footprint, footprintErr := readCoreDarwinPhysicalFootprint(probeCtx, process.pid)
		if footprintErr != nil {
			process.PhysicalFootprintStatus = coreErrorStatus(footprintErr)
			process.PhysicalFootprintUnavailable = footprintErr.Error()
			continue
		}
		process.PhysicalFootprintBytes = footprint
		process.PhysicalFootprintStatus = "available"
		process.PhysicalFootprintSource = "macOS footprint phys_footprint"
		process.PhysicalFootprintUnavailable = ""
	}
	return samples, nil
}

func readCoreDarwinProcessTreePIDs(ctx context.Context, rootPID int) ([]int, error) {
	if rootPID <= 0 {
		return nil, errors.New("Core process PID is invalid")
	}
	pgrepPath, err := exec.LookPath("pgrep")
	if err != nil {
		return nil, fmt.Errorf("find pgrep for Core process-tree discovery: %w", err)
	}
	const maxProcessTreeSize = 64
	pids := []int{rootPID}
	seen := map[int]struct{}{rootPID: {}}
	for index := 0; index < len(pids); index++ {
		output, err := exec.CommandContext(ctx, pgrepPath, "-P", strconv.Itoa(pids[index])).Output()
		if err != nil {
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
				return nil, fmt.Errorf("discover children of Core PID %d: %w", pids[index], err)
			}
		}
		for _, line := range strings.Fields(string(output)) {
			pid, parseErr := strconv.Atoi(line)
			if parseErr != nil || pid <= 0 {
				return nil, fmt.Errorf("pgrep returned invalid child PID %q", line)
			}
			if _, exists := seen[pid]; exists {
				continue
			}
			if len(pids) >= maxProcessTreeSize {
				return nil, fmt.Errorf("Core process tree exceeds the %d-process observation bound", maxProcessTreeSize)
			}
			seen[pid] = struct{}{}
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

func readCoreDarwinPhysicalFootprint(ctx context.Context, pid int) (uint64, error) {
	if pid <= 0 {
		return 0, errors.New("process footprint PID is invalid")
	}
	footprintPath, err := exec.LookPath("footprint")
	if err != nil {
		return 0, fmt.Errorf("find macOS footprint utility: %w", err)
	}
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	output, err := exec.CommandContext(
		probeCtx, footprintPath, "-p", strconv.Itoa(pid),
		"--format", "bytes", "--noCategories",
	).CombinedOutput()
	if err != nil {
		return 0, fmt.Errorf("read physical footprint for managed PID %d: %w: %s", pid, err, strings.TrimSpace(string(output)))
	}
	return parseCorePhysicalFootprint(string(output))
}

func readCoreProcessPhysicalFootprint(ctx context.Context, pid int) (uint64, error) {
	return readCoreDarwinPhysicalFootprint(ctx, pid)
}

func appendCoreDarwinCPUMetrics(ctx context.Context, snapshot *corePlatformSnapshot) {
	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	output, err := exec.CommandContext(probeCtx, "top", "-l", "2", "-s", "1", "-n", "0", "-stats", "pid,ppid,cpu,mem,command").Output()
	if err != nil {
		appendUnavailableCoreCPUMetrics(snapshot, fmt.Errorf("read system CPU with top: %w", err))
		return
	}
	user, system, idle, err := parseCoreTopCPUUsage(string(output))
	if err != nil {
		appendUnavailableCoreCPUMetrics(snapshot, err)
		return
	}
	source := "top second sample; process-level ps %cpu is a lifetime average"
	snapshot.Measurements = append(snapshot.Measurements,
		coreReading{Name: "system_cpu_user_percent", Value: user, Unit: "percent", Status: "available", Source: source, Confidence: 0.9},
		coreReading{Name: "system_cpu_system_percent", Value: system, Unit: "percent", Status: "available", Source: source, Confidence: 0.9},
		coreReading{Name: "system_cpu_idle_percent", Value: idle, Unit: "percent", Status: "available", Source: source, Confidence: 0.9},
		coreReading{Name: "system_cpu_utilization", Value: user + system, Unit: "percent", Status: "available", Source: source, Confidence: 0.9},
	)
}

func appendUnavailableCoreCPUMetrics(snapshot *corePlatformSnapshot, err error) {
	for _, metric := range []string{
		"system_cpu_user_percent", "system_cpu_system_percent",
		"system_cpu_idle_percent", "system_cpu_utilization",
	} {
		snapshot.Measurements = append(snapshot.Measurements, coreReading{
			Name: metric, Unit: "percent", Status: coreErrorStatus(err),
			Source: "top -l 2 -s 1", Reason: err.Error(), Confidence: 0,
		})
	}
}

func appendCoreDarwinLoadMetrics(ctx context.Context, snapshot *corePlatformSnapshot) {
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	output, err := exec.CommandContext(probeCtx, "sysctl", "-n", "vm.loadavg").Output()
	if err != nil {
		appendUnavailableCoreLoadMetrics(snapshot, fmt.Errorf("read system load average: %w", err))
		return
	}
	values, err := parseCoreLoadAverage(string(output))
	if err != nil {
		appendUnavailableCoreLoadMetrics(snapshot, err)
		return
	}
	for index, name := range []string{"system_load_1m", "system_load_5m", "system_load_15m"} {
		snapshot.Measurements = append(snapshot.Measurements, coreReading{
			Name: name, Value: values[index], Unit: "load", Status: "available",
			Source: "sysctl vm.loadavg", Confidence: 0.95,
		})
	}
}

func appendUnavailableCoreLoadMetrics(snapshot *corePlatformSnapshot, err error) {
	for _, name := range []string{"system_load_1m", "system_load_5m", "system_load_15m"} {
		snapshot.Measurements = append(snapshot.Measurements, coreReading{
			Name: name, Unit: "load", Status: coreErrorStatus(err),
			Source: "sysctl vm.loadavg", Reason: err.Error(), Confidence: 0,
		})
	}
}

func appendCoreDarwinDiskIOMetrics(ctx context.Context, snapshot *corePlatformSnapshot) {
	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	output, err := exec.CommandContext(probeCtx, "iostat", "-d", "1", "2").Output()
	if err != nil {
		appendUnavailableCoreDiskIOMetrics(snapshot, fmt.Errorf("read disk activity with iostat: %w", err))
		return
	}
	transfers, megabytes, err := parseCoreDarwinIOStat(string(output))
	if err != nil {
		appendUnavailableCoreDiskIOMetrics(snapshot, err)
		return
	}
	snapshot.Measurements = append(snapshot.Measurements,
		coreReading{Name: "disk_transfers_per_second", Value: transfers, Unit: "transfers/second", Status: "available", Source: "iostat -d; last sample across devices", Confidence: 0.9},
		coreReading{Name: "disk_megabytes_per_second", Value: megabytes, Unit: "MB/second", Status: "available", Source: "iostat -d; last sample across devices", Confidence: 0.9},
		coreReading{
			Name: "disk_io_pressure", Unit: "status", Status: "unavailable",
			Source: "iostat -d", Reason: "iostat reports throughput but not a normalized disk queue/saturation signal; no pressure threshold is available",
			Confidence: 0,
		},
	)
}

func appendUnavailableCoreDiskIOMetrics(snapshot *corePlatformSnapshot, err error) {
	for _, metric := range []struct {
		name string
		unit string
	}{
		{"disk_transfers_per_second", "transfers/second"},
		{"disk_megabytes_per_second", "MB/second"},
	} {
		snapshot.Measurements = append(snapshot.Measurements, coreReading{
			Name: metric.name, Unit: metric.unit, Status: coreErrorStatus(err),
			Source: "iostat -d", Reason: err.Error(), Confidence: 0,
		})
	}
	snapshot.Measurements = append(snapshot.Measurements, coreReading{
		Name: "disk_io_pressure", Unit: "status", Status: "unavailable",
		Source: "iostat -d", Reason: "macOS does not provide a normalized disk queue/saturation signal through this adapter",
		Confidence: 0,
	})
}

func appendCoreDarwinVMMetrics(ctx context.Context, snapshot *corePlatformSnapshot) {
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(probeCtx, "vm_stat").Output()
	if err != nil {
		appendUnavailableCoreDarwinVMMetrics(snapshot, fmt.Errorf("read macOS VM counters: %w", err))
		return
	}
	pageSize, counters, err := parseCoreDarwinVMStat(string(output))
	if err != nil {
		appendUnavailableCoreDarwinVMMetrics(snapshot, err)
		return
	}
	snapshot.ResourceCountersAt = time.Now().UTC()
	snapshot.Measurements = append(snapshot.Measurements,
		corePlatformReading("vm_page_size_bytes", "bytes", "vm_stat page-size header", pageSize, nil),
	)
	for _, metric := range []struct {
		name string
		key  string
	}{
		{name: "memory_free_bytes", key: "Pages free"},
		{name: "memory_active_bytes", key: "Pages active"},
		{name: "memory_inactive_bytes", key: "Pages inactive"},
		{name: "memory_speculative_bytes", key: "Pages speculative"},
		{name: "memory_wired_bytes", key: "Pages wired down"},
		{name: "memory_purgeable_bytes", key: "Pages purgeable"},
		{name: "memory_file_backed_bytes", key: "File-backed pages"},
		{name: "memory_anonymous_bytes", key: "Anonymous pages"},
		{name: "memory_compressed_stored_bytes", key: "Pages stored in compressor"},
		{name: "memory_compressed_occupied_bytes", key: "Pages occupied by compressor"},
	} {
		pages, ok := counters[metric.key]
		if !ok {
			snapshot.Measurements = append(snapshot.Measurements, coreReading{
				Name: metric.name, Unit: "bytes", Status: "unavailable",
				Source: "vm_stat " + metric.key, Reason: "vm_stat omitted this page counter", Confidence: 0,
			})
			continue
		}
		if pages > ^uint64(0)/pageSize {
			snapshot.Measurements = append(snapshot.Measurements, coreReading{
				Name: metric.name, Unit: "bytes", Status: "unavailable",
				Source: "vm_stat " + metric.key, Reason: "page count overflows byte conversion", Confidence: 0,
			})
			continue
		}
		snapshot.Measurements = append(snapshot.Measurements, corePlatformReading(
			metric.name, "bytes", "vm_stat "+metric.key+" × page size", pages*pageSize, nil,
		))
	}
	for _, metric := range []struct {
		name string
		key  string
		unit string
	}{
		{name: "page_faults_total", key: "Translation faults", unit: "faults"},
		{name: "pageins_total", key: "Pageins", unit: "pages"},
		{name: "pageouts_total", key: "Pageouts", unit: "pages"},
		{name: "swapins_total", key: "Swapins", unit: "pages"},
		{name: "swapouts_total", key: "Swapouts", unit: "pages"},
	} {
		value, ok := counters[metric.key]
		if !ok {
			snapshot.Measurements = append(snapshot.Measurements, coreReading{
				Name: metric.name, Unit: metric.unit, Status: "unavailable",
				Source: "vm_stat " + metric.key, Reason: "vm_stat omitted this cumulative counter", Confidence: 0,
			})
			continue
		}
		snapshot.Measurements = append(snapshot.Measurements, corePlatformReading(
			metric.name, metric.unit, "vm_stat cumulative "+metric.key, value, nil,
		))
	}
	free, freeOK := counters["Pages free"]
	inactive, inactiveOK := counters["Pages inactive"]
	speculative, speculativeOK := counters["Pages speculative"]
	if freeOK && inactiveOK && speculativeOK &&
		free <= ^uint64(0)-inactive && free+inactive <= ^uint64(0)-speculative &&
		free+inactive+speculative <= ^uint64(0)/pageSize {
		available := (free + inactive + speculative) * pageSize
		snapshot.Measurements = append(snapshot.Measurements, corePlatformReading(
			"memory_available_bytes", "bytes",
			"vm_stat free+inactive+speculative pages; matches existing no-swap preflight metric",
			available, nil,
		))
	} else {
		snapshot.Measurements = append(snapshot.Measurements, coreReading{
			Name: "memory_available_bytes", Unit: "bytes", Status: "unavailable",
			Source: "vm_stat free+inactive+speculative pages",
			Reason: "one or more page counters are missing or overflow byte conversion", Confidence: 0,
		})
	}
}

func appendUnavailableCoreDarwinVMMetrics(snapshot *corePlatformSnapshot, err error) {
	for _, metric := range []struct {
		name string
		unit string
	}{
		{"vm_page_size_bytes", "bytes"},
		{"memory_free_bytes", "bytes"},
		{"memory_active_bytes", "bytes"},
		{"memory_inactive_bytes", "bytes"},
		{"memory_speculative_bytes", "bytes"},
		{"memory_wired_bytes", "bytes"},
		{"memory_purgeable_bytes", "bytes"},
		{"memory_file_backed_bytes", "bytes"},
		{"memory_anonymous_bytes", "bytes"},
		{"memory_compressed_stored_bytes", "bytes"},
		{"memory_compressed_occupied_bytes", "bytes"},
		{"memory_available_bytes", "bytes"},
		{"page_faults_total", "faults"},
		{"pageins_total", "pages"},
		{"pageouts_total", "pages"},
		{"swapins_total", "pages"},
		{"swapouts_total", "pages"},
	} {
		snapshot.Measurements = append(snapshot.Measurements, coreReading{
			Name: metric.name, Unit: metric.unit, Status: coreErrorStatus(err),
			Source: "vm_stat", Reason: err.Error(), Confidence: 0,
		})
	}
}

func readCoreDarwinSwapBytes() (uint64, uint64, error) {
	raw, err := syscall.Sysctl("vm.swapusage")
	if err != nil {
		return 0, 0, fmt.Errorf("read macOS swap usage: %w", err)
	}
	bytes := []byte(raw)
	if len(bytes) < 24 {
		return 0, 0, fmt.Errorf("read macOS swap usage: short xsw_usage (%d bytes)", len(bytes))
	}
	free := binary.LittleEndian.Uint64(bytes[8:16])
	used := binary.LittleEndian.Uint64(bytes[16:24])
	return used, free, nil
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

func readCoreDarwinNetworkCounters(ctx context.Context) (uint64, uint64, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(probeCtx, "netstat", "-ibn").Output()
	if err != nil {
		return 0, 0, fmt.Errorf("read interface byte counters with netstat: %w", err)
	}
	var received, sent uint64
	found := false
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 10 || !strings.HasPrefix(fields[2], "<Link#") || fields[0] == "lo0" {
			continue
		}
		byteIndexes := [2]int{5, 8}
		if len(fields) >= 11 {
			byteIndexes = [2]int{6, 9}
		}
		rx, rxErr := strconv.ParseUint(fields[byteIndexes[0]], 10, 64)
		tx, txErr := strconv.ParseUint(fields[byteIndexes[1]], 10, 64)
		if rxErr != nil || txErr != nil {
			continue
		}
		received += rx
		sent += tx
		found = true
	}
	if !found {
		return 0, 0, fmt.Errorf("netstat returned no non-loopback link counters")
	}
	return received, sent, nil
}

func readCoreDarwinProcessCounts(ctx context.Context) (int, int, error, error) {
	processCtx, cancelProcesses := context.WithTimeout(ctx, 3*time.Second)
	processOutput, processErr := exec.CommandContext(processCtx, "ps", "-ax", "-o", "pid=").Output()
	cancelProcesses()
	threadCtx, cancelThreads := context.WithTimeout(ctx, 3*time.Second)
	threadOutput, threadErr := exec.CommandContext(threadCtx, "ps", "-M", "-ax", "-o", "pid=").Output()
	cancelThreads()
	if processErr != nil {
		processErr = fmt.Errorf("count process rows with ps: %w", processErr)
	}
	if threadErr != nil {
		threadErr = fmt.Errorf("count thread rows with ps: %w", threadErr)
	}
	return len(strings.Fields(string(processOutput))), len(strings.Fields(string(threadOutput))), processErr, threadErr
}

func readCoreDarwinHardwareCapabilities(ctx context.Context) []coreCapability {
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	output, err := exec.CommandContext(probeCtx, "system_profiler", "SPDisplaysDataType", "-json").Output()
	if err != nil {
		status := coreErrorStatus(err)
		if probeCtx.Err() != nil {
			status = "inaccessible"
		}
		return []coreCapability{
			{Name: "gpu_inventory", Status: status, Source: "system_profiler SPDisplaysDataType", Detail: "GPU inventory probe did not complete."},
			{Name: "display_inventory", Status: status, Source: "system_profiler SPDisplaysDataType", Detail: "Display inventory probe did not complete."},
			{Name: "metal_family_support", Status: status, Source: "system_profiler SPDisplaysDataType", Detail: "Metal support was not established."},
		}
	}
	var document map[string][]map[string]json.RawMessage
	if err := json.Unmarshal(output, &document); err != nil {
		return []coreCapability{
			{Name: "gpu_inventory", Status: "unavailable", Source: "system_profiler SPDisplaysDataType", Detail: "Output was not valid structured data."},
			{Name: "display_inventory", Status: "unavailable", Source: "system_profiler SPDisplaysDataType", Detail: "Output was not valid structured data."},
			{Name: "metal_family_support", Status: "unavailable", Source: "system_profiler SPDisplaysDataType", Detail: "Output was not valid structured data."},
		}
	}
	rows := document["SPDisplaysDataType"]
	displayCount := 0
	metalReported := false
	for _, row := range rows {
		var displays []json.RawMessage
		if raw := row["spdisplays_ndrvs"]; len(raw) > 0 {
			_ = json.Unmarshal(raw, &displays)
			displayCount += len(displays)
		}
		if raw := row["spdisplays_mtlgpufamilysupport"]; len(raw) > 0 && string(raw) != "null" {
			metalReported = true
		}
	}
	gpuStatus, gpuDetail := "unavailable", "No GPU entries were reported."
	if len(rows) > 0 {
		gpuStatus = "available"
		gpuDetail = fmt.Sprintf("%d GPU entry/entries; identifying strings withheld", len(rows))
	}
	displayStatus, displayDetail := "unavailable", "No displays were reported."
	if displayCount > 0 {
		displayStatus = "available"
		displayDetail = fmt.Sprintf("%d display entry/entries; serial numbers and names withheld", displayCount)
	}
	metalStatus, metalDetail := "unavailable", "system_profiler did not expose a Metal GPU-family capability."
	if metalReported {
		metalStatus = "available"
		metalDetail = "Metal GPU-family capability was reported; exact model and identifiers withheld."
	}
	return []coreCapability{
		{Name: "gpu_inventory", Status: gpuStatus, Source: "system_profiler SPDisplaysDataType", Detail: gpuDetail},
		{Name: "display_inventory", Status: displayStatus, Source: "system_profiler SPDisplaysDataType", Detail: displayDetail},
		{Name: "metal_family_support", Status: metalStatus, Source: "system_profiler SPDisplaysDataType", Detail: metalDetail},
	}
}

func coreStaticCapabilitiesNotProbed() []coreCapability {
	return []coreCapability{
		{Name: "gpu_inventory", Status: "not_probed", Source: "system_profiler SPDisplaysDataType"},
		{Name: "display_inventory", Status: "not_probed", Source: "system_profiler SPDisplaysDataType"},
		{Name: "metal_family_support", Status: "not_probed", Source: "system_profiler SPDisplaysDataType"},
	}
}

func runCoreGPUProbe(ctx context.Context) (coreGPUProbeResult, error) {
	result := coreGPUProbeResult{Status: "unavailable", Interface: "Metal"}
	swiftPath, err := exec.LookPath("swift")
	if err != nil {
		result.Detail = "Swift is not installed; no GPU action was attempted."
		return result, nil
	}
	source := `import Foundation
import Darwin
import Metal

struct ProbeResult: Codable {
    let status: String
    let work_items: Int
    let verified: Bool
    let detail: String
}

func emit(_ status: String, _ count: Int, _ verified: Bool, _ detail: String) {
    let result = ProbeResult(status: status, work_items: count, verified: verified, detail: detail)
    if let data = try? JSONEncoder().encode(result), let text = String(data: data, encoding: .utf8) {
        print(text)
    }
}

guard let device = MTLCreateSystemDefaultDevice() else {
    emit("unavailable", 0, false, "No Metal device is exposed to this process.")
    exit(0)
}

let count = 32
let source = """
#include <metal_stdlib>
using namespace metal;
kernel void hami_add_one(const device uint* input [[buffer(0)]],
                         device uint* output [[buffer(1)]],
                         uint index [[thread_position_in_grid]]) {
    if (index < 32) {
        output[index] = input[index] + 1;
    }
}
"""

do {
    let library = try device.makeLibrary(source: source, options: nil)
    guard let function = library.makeFunction(name: "hami_add_one") else {
        emit("failed", 0, false, "Metal kernel function was not created.")
        exit(1)
    }
    let pipeline = try device.makeComputePipelineState(function: function)
    let queue = device.makeCommandQueue()
    guard let queue else {
        emit("failed", 0, false, "Metal command queue was not created.")
        exit(1)
    }
    let input = (0..<count).map(UInt32.init)
    let byteCount = count * MemoryLayout<UInt32>.stride
    let inputBuffer = input.withUnsafeBytes { bytes in
        device.makeBuffer(bytes: bytes.baseAddress!, length: byteCount, options: .storageModeShared)
    }
    guard let inputBuffer, let outputBuffer = device.makeBuffer(length: byteCount, options: .storageModeShared),
          let command = queue.makeCommandBuffer(),
          let encoder = command.makeComputeCommandEncoder() else {
        emit("failed", 0, false, "Metal buffers or command encoder were not created.")
        exit(1)
    }
    encoder.setComputePipelineState(pipeline)
    encoder.setBuffer(inputBuffer, offset: 0, index: 0)
    encoder.setBuffer(outputBuffer, offset: 0, index: 1)
    let width = min(count, pipeline.maxTotalThreadsPerThreadgroup)
    encoder.dispatchThreadgroups(
        MTLSize(width: (count + width - 1) / width, height: 1, depth: 1),
        threadsPerThreadgroup: MTLSize(width: width, height: 1, depth: 1)
    )
    encoder.endEncoding()
    command.commit()
    command.waitUntilCompleted()
    guard command.status == .completed else {
        emit("failed", 0, false, "Metal command buffer did not complete.")
        exit(1)
    }
    let values = outputBuffer.contents().bindMemory(to: UInt32.self, capacity: count)
    let verified = (0..<count).allSatisfy { values[$0] == UInt32($0 + 1) }
    emit(verified ? "passed" : "failed", count, verified, "A bounded 32-item integer kernel ran through the OS Metal API.")
    if !verified {
        exit(1)
    }
} catch {
    emit("failed", 0, false, "Metal shader compilation or dispatch failed.")
    exit(1)
}
`
	tempFile, err := os.CreateTemp("", "hami-metal-probe-*.swift")
	if err != nil {
		return result, fmt.Errorf("create temporary Metal probe: %w", err)
	}
	tempPath := tempFile.Name()
	defer func() { _ = os.Remove(tempPath) }()
	if _, err := tempFile.WriteString(source); err != nil {
		_ = tempFile.Close()
		return result, fmt.Errorf("write temporary Metal probe: %w", err)
	}
	if err := tempFile.Close(); err != nil {
		return result, fmt.Errorf("close temporary Metal probe: %w", err)
	}
	command := exec.CommandContext(ctx, swiftPath, tempPath)
	output, err := command.Output()
	if err != nil {
		if ctx.Err() != nil {
			return result, fmt.Errorf("Metal probe timed out: %w", ctx.Err())
		}
		return result, fmt.Errorf("run bounded Swift Metal probe: %w", err)
	}
	var probe coreGPUProbeResult
	if err := json.Unmarshal(output, &probe); err != nil {
		return result, fmt.Errorf("decode bounded Metal probe result: %w", err)
	}
	if probe.Status == "passed" && probe.WorkItems == 32 && probe.Verified {
		return probe, nil
	}
	if probe.Status == "unavailable" {
		return probe, nil
	}
	return probe, fmt.Errorf("Metal probe returned status %q (work_items=%d, verified=%t)", probe.Status, probe.WorkItems, probe.Verified)
}
