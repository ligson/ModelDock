package monitor

import (
	"context"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/modeldock/modeldock/internal/bgexec"
	"github.com/modeldock/modeldock/internal/host"
)

type GPU struct {
	Name        string  `json:"name"`
	Util        float64 `json:"util"`
	MemoryUsed  uint64  `json:"memoryUsedMB"`
	MemoryTotal uint64  `json:"memoryTotalMB"`
	Temperature float64 `json:"temperature"`
}

type Sample struct {
	Timestamp            time.Time `json:"timestamp"`
	CPU                  float64   `json:"cpu"`
	Memory               float64   `json:"memory"`
	MemoryUsed           uint64    `json:"memoryUsedMB"`
	MemoryTotal          uint64    `json:"memoryTotalMB"`
	DiskRead             float64   `json:"diskReadMBps"`
	DiskWrite            float64   `json:"diskWriteMBps"`
	GPUs                 []GPU     `json:"gpus"`
	CPUTemperature       float64   `json:"cpuTemperature"`
	TemperatureAvailable bool      `json:"temperatureAvailable"`
	FanRPM               float64   `json:"fanRPM"`
	FanAvailable         bool      `json:"fanAvailable"`
}

type Hardware struct {
	OS              string  `json:"os"`
	Arch            string  `json:"arch"`
	CPUCores        int     `json:"cpuCores"`
	CPULogicalCores int     `json:"cpuLogicalCores"`
	DiskTotalGB     float64 `json:"diskTotalGB"`
	DiskFreeGB      float64 `json:"diskFreeGB"`
	GPUs            []GPU   `json:"gpus"`
	UnifiedMemory   bool    `json:"unifiedMemory"`
	UnifiedMemoryGB uint64  `json:"unifiedMemoryGB"`
}

func HardwareInfo(ctx context.Context, capability host.Capability) Hardware {
	total, free := diskCapacity(ctx)
	hardware := Hardware{OS: capability.OS, Arch: capability.Arch, CPUCores: runtime.NumCPU(), CPULogicalCores: runtime.NumCPU(), DiskTotalGB: total, DiskFreeGB: free, UnifiedMemory: runtime.GOOS == "darwin" && runtime.GOARCH == "arm64", UnifiedMemoryGB: capability.MemoryGB}
	hardware.GPUs = make([]GPU, 0, len(capability.GPUs))
	for _, gpu := range capability.GPUs {
		hardware.GPUs = append(hardware.GPUs, GPU{Name: gpu.Name, MemoryTotal: gpu.MemoryGB * 1024})
	}
	if hardware.UnifiedMemory && len(hardware.GPUs) == 0 {
		hardware.GPUs = append(hardware.GPUs, GPU{Name: "Apple GPU", MemoryTotal: capability.MemoryGB * 1024})
	}
	return hardware
}

func diskCapacity(ctx context.Context) (float64, float64) {
	lines := strings.Split(strings.TrimSpace(command(ctx, "df", "-k", "/")), "\n")
	if len(lines) > 1 {
		lines = lines[len(lines)-1:]
	}
	fields := strings.Fields(strings.Join(lines, " "))
	if len(fields) < 4 {
		return 0, 0
	}
	total, free := parseUint(fields[1]), parseUint(fields[3])
	return float64(total) / 1024 / 1024, float64(free) / 1024 / 1024
}

func SampleNow(ctx context.Context) Sample {
	sample := Sample{Timestamp: time.Now().UTC(), GPUs: nvidia(ctx)}
	if sample.GPUs == nil {
		sample.GPUs = []GPU{}
	}
	sample.CPU = cpu(ctx)
	sample.Memory, sample.MemoryUsed, sample.MemoryTotal = memory(ctx)
	sample.DiskRead, sample.DiskWrite = disk(ctx)
	sample.CPUTemperature, sample.TemperatureAvailable, sample.FanRPM, sample.FanAvailable = sensors(ctx)
	return sample
}

func command(ctx context.Context, name string, args ...string) string {
	out, err := bgexec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func cpu(ctx context.Context) float64 {
	if runtime.GOOS == "windows" {
		return parseFloat(command(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "(Get-Counter '\\Processor(_Total)\\% Processor Time').CounterSamples[0].CookedValue"))
	}
	if runtime.GOOS == "darwin" {
		lines := strings.Split(command(ctx, "top", "-l", "1", "-n", "0"), "\n")
		for _, line := range lines {
			if strings.HasPrefix(strings.TrimSpace(line), "CPU usage:") {
				return parsePercent(line)
			}
		}
	}
	return parsePercent(command(ctx, "sh", "-c", `top -b -n1 | awk '/Cpu\(s\)/{print 100-$8}'`))
}

func memory(ctx context.Context) (float64, uint64, uint64) {
	if runtime.GOOS == "windows" {
		value := strings.Fields(command(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "$x=Get-CimInstance Win32_OperatingSystem; \"$x.TotalVisibleMemorySize $x.FreePhysicalMemory\""))
		if len(value) >= 2 {
			total, free := parseUint(value[0]), parseUint(value[1])
			used := total - free
			return ratio(used, total), used / 1024, total / 1024
		}
	}
	if runtime.GOOS == "darwin" {
		total := parseUint(command(ctx, "sysctl", "-n", "hw.memsize"))
		page := parseUint(command(ctx, "sysctl", "-n", "hw.pagesize"))
		if page == 0 {
			page = 4096
		}
		stats := command(ctx, "vm_stat")
		used := uint64(0)
		for _, line := range strings.Split(stats, "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			n := parseUint(strings.TrimSuffix(fields[len(fields)-1], ".")) * page
			if strings.Contains(line, "Pages active") || strings.Contains(line, "Pages wired") || strings.Contains(line, "Pages occupied by compressor") {
				used += n
			}
		}
		if total > 0 {
			return ratio(used, total), used / (1024 * 1024), total / (1024 * 1024)
		}
	}
	fields := strings.Fields(command(ctx, "sh", "-c", "awk '/MemTotal|MemAvailable/{print $2}' /proc/meminfo"))
	if len(fields) >= 2 {
		total, available := parseUint(fields[0]), parseUint(fields[1])
		used := total - available
		return ratio(used, total), used / 1024, total / 1024
	}
	return 0, 0, 0
}

func disk(ctx context.Context) (float64, float64) {
	if runtime.GOOS == "darwin" {
		fields := strings.Fields(command(ctx, "sh", "-c", "iostat -d -c 2 -w 1 2>/dev/null | tail -1"))
		total := 0.0
		for index := 2; index < len(fields); index += 3 {
			total += parseFloat(fields[index])
		}
		return total, 0
	}
	line := command(ctx, "sh", "-c", "iostat -d 1 2 2>/dev/null | tail -1")
	fields := strings.Fields(line)
	if len(fields) >= 2 {
		return parseFloat(fields[len(fields)-2]) / 1024, parseFloat(fields[len(fields)-1]) / 1024
	}
	return 0, 0
}

func nvidia(ctx context.Context) []GPU {
	text := command(ctx, "nvidia-smi", "--query-gpu=name,utilization.gpu,memory.used,memory.total,temperature.gpu", "--format=csv,noheader,nounits")
	var result []GPU
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Split(line, ",")
		if len(fields) < 5 {
			continue
		}
		result = append(result, GPU{Name: strings.TrimSpace(fields[0]), Util: parseFloat(fields[1]), MemoryUsed: parseUint(fields[2]), MemoryTotal: parseUint(fields[3]), Temperature: parseFloat(fields[4])})
	}
	if runtime.GOOS == "darwin" {
		text := command(ctx, "sh", "-c", `ioreg -l -w 0 -c IOAccelerator 2>/dev/null`)
		util := 0.0
		for _, key := range []string{"Device Utilization %", "Renderer Utilization %", "Tiler Utilization %"} {
			pattern := regexp.MustCompile(`"` + regexp.QuoteMeta(key) + `"\s*=\s*([0-9.]+)`)
			if match := pattern.FindStringSubmatch(text); len(match) == 2 && parseFloat(match[1]) > util {
				util = parseFloat(match[1])
			}
		}
		if util > 0 || strings.Contains(text, "IOAccelerator") {
			gpu := GPU{Name: "Apple GPU", Util: util}
			if temperature, ok := platformGPUTemperature(); ok {
				gpu.Temperature = temperature
			}
			return []GPU{gpu}
		}
	}
	return result
}

func sensors(ctx context.Context) (float64, bool, float64, bool) {
	if runtime.GOOS == "darwin" {
		if temperature, temperatureOK, fan, fanOK := platformSensors(); temperatureOK || fanOK {
			return temperature, temperatureOK, fan, fanOK
		}
		text := command(ctx, "powermetrics", "--show-all", "-n", "1", "-i", "100")
		temperature := sensorValue(text, `(?i)(?:CPU die temperature|CPU temperature|temperature)\s*[:=]\s*([0-9.]+)`)
		if temperature == 0 {
			ioreg := command(ctx, "sh", "-c", `ioreg -r -c AppleSmartBattery -l 2>/dev/null`)
			value := sensorValue(ioreg, `"(?:Temperature|VirtualTemperature)"\s*=\s*([0-9]+)`)
			if value > 200 {
				temperature = value / 100
			}
		}
		fan := sensorValue(text, `(?i)(?:Fan|fan speed)\s*[:=]\s*([0-9.]+)`)
		return temperature, temperature > 0, fan, fan > 0
	}
	if runtime.GOOS == "windows" {
		value := parseFloat(command(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "(Get-CimInstance MSAcpi_ThermalZoneTemperature | Select-Object -First 1 -ExpandProperty CurrentTemperature)"))
		if value > 2732 {
			value = value/10 - 273.15
		}
		return value, value > 0, 0, false
	}
	text := command(ctx, "sh", "-c", "sensors 2>/dev/null")
	temperature := sensorValue(text, `(?i)(?:Tctl|Package id 0|CPU Temperature).*?\+([0-9.]+)`)
	fan := sensorValue(text, `(?i)fan[0-9]*:\s*([0-9.]+)`)
	return temperature, temperature > 0, fan, fan > 0
}

func sensorValue(text, expression string) float64 {
	if match := regexp.MustCompile(expression).FindStringSubmatch(text); len(match) == 2 {
		return parseFloat(match[1])
	}
	return 0
}

func parseFloat(value string) float64 {
	value = strings.TrimSpace(strings.TrimSuffix(value, "%"))
	n, _ := strconv.ParseFloat(value, 64)
	return n
}
func parseUint(value string) uint64 {
	n, _ := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
	return n
}
func parsePercent(value string) float64 {
	for _, part := range strings.FieldsFunc(value, func(r rune) bool { return r == '%' || r == ',' }) {
		if n := parseFloat(part); n > 0 && n <= 100 {
			return n
		}
	}
	return 0
}
func ratio(used, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return float64(used) * 100 / float64(total)
}
