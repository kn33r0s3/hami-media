//go:build !darwin && !linux

package hamicore

import (
	"context"
	"errors"
)

func readManagedProcessExecutable(pid int, processCommand string) (string, error) {
	if pid <= 0 {
		return "", errors.New("managed process PID is invalid")
	}
	if processCommand == "" {
		return "", errors.New("ps omitted the managed process executable")
	}
	return processCommand, nil
}

func readCoreHostInfo() (coreHostInfo, error) {
	return coreHostInfo{}, errors.New("no supported host information reader is implemented for this platform")
}

func readCoreProcessCPUSeconds() (float64, error) {
	return 0, errors.New("no supported process CPU reader is implemented for this platform")
}

func readCoreProcessRSSBytes() (uint64, error) {
	return 0, errors.New("no supported process RSS reader is implemented for this platform")
}

func readCoreProcessPhysicalFootprint(context.Context, int) (uint64, error) {
	return 0, errors.New("no supported per-process physical footprint reader is implemented for this platform")
}

func readCorePlatformSnapshot(_ context.Context, includeStatic bool) (corePlatformSnapshot, error) {
	snapshot := corePlatformSnapshot{}
	for _, metric := range []struct {
		name string
		unit string
	}{
		{"physical_cpus", "count"},
		{"processes", "count"},
		{"threads", "count"},
		{"memory_available_bytes", "bytes"},
		{"swap_used_bytes", "bytes"},
		{"swap_free_bytes", "bytes"},
		{"storage_total_bytes", "bytes"},
		{"storage_available_bytes", "bytes"},
		{"network_interfaces", "count"},
		{"network_interfaces_up", "count"},
		{"network_receive_bytes", "bytes"},
		{"network_transmit_bytes", "bytes"},
		{"memory_pressure_level", "level"},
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
		{"page_faults_total", "faults"},
		{"pageins_total", "pages"},
		{"pageouts_total", "pages"},
		{"swapins_total", "pages"},
		{"swapouts_total", "pages"},
		{"system_cpu_idle_percent", "percent"},
		{"system_load_1m", "load"},
		{"system_load_5m", "load"},
		{"system_load_15m", "load"},
		{"process_inventory", "status"},
	} {
		snapshot.Measurements = append(snapshot.Measurements, coreReading{
			Name: metric.name, Unit: metric.unit, Status: "unavailable",
			Source: "Hami Core v0", Reason: "no supported reader is implemented for this platform",
			Confidence: 0,
		})
	}
	if includeStatic {
		snapshot.Capabilities = []coreCapability{
			{Name: "gpu_inventory", Status: "unavailable", Source: "Hami Core v0", Detail: "No platform inventory reader is implemented."},
			{Name: "display_inventory", Status: "unavailable", Source: "Hami Core v0", Detail: "No platform inventory reader is implemented."},
			{Name: "metal_family_support", Status: "unavailable", Source: "Hami Core v0", Detail: "Metal is only probed on macOS."},
		}
	} else {
		snapshot.Capabilities = coreStaticCapabilitiesNotProbed()
	}
	snapshot.Capabilities = append(snapshot.Capabilities,
		coreCapability{Name: "gpu_driver_mapping", Status: "not_probed", Source: "Hami Core v0"},
		coreCapability{Name: "network_driver_mapping", Status: "not_probed", Source: "Hami Core v0"},
	)
	return snapshot, nil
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

func coreStaticCapabilitiesNotProbed() []coreCapability {
	return []coreCapability{
		{Name: "gpu_inventory", Status: "not_probed", Source: "Hami Core v0"},
		{Name: "display_inventory", Status: "not_probed", Source: "Hami Core v0"},
		{Name: "metal_family_support", Status: "not_probed", Source: "Hami Core v0"},
	}
}

func runCoreGPUProbe(context.Context) (coreGPUProbeResult, error) {
	return coreGPUProbeResult{
		Status:    "unavailable",
		Interface: "Metal",
		Detail:    "Metal compute probing is only supported on macOS.",
	}, nil
}
