package runtime

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"

	"github.com/modeldock/modeldock/internal/bgexec"
)

type ProcessInfo struct {
	PID     int    `json:"pid"`
	Name    string `json:"name"`
	Command string `json:"command"`
	Managed bool   `json:"managed"`
}

func OrphanProcesses() ([]ProcessInfo, error) {
	if runtime.GOOS == "windows" {
		return windowsProcesses()
	}
	out, err := bgexec.Command("ps", "-axo", "pid=,comm=,args=").Output()
	if err != nil {
		return nil, fmt.Errorf("读取后台运行时失败：%w", err)
	}
	items := make([]ProcessInfo, 0)
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid == os.Getpid() {
			continue
		}
		command := strings.TrimSpace(strings.TrimPrefix(line, fields[0]))
		if !isManagedRuntimeCommand(command) {
			continue
		}
		items = append(items, ProcessInfo{PID: pid, Name: fields[1], Command: command, Managed: true})
	}
	return items, nil
}

func StopProcess(pid int) error {
	if pid <= 1 || pid == os.Getpid() {
		return fmt.Errorf("拒绝停止该进程")
	}
	items, err := OrphanProcesses()
	if err != nil {
		return err
	}
	allowed := false
	for _, item := range items {
		if item.PID == pid && item.Managed {
			allowed = true
			break
		}
	}
	if !allowed {
		return fmt.Errorf("只能停止 ModelDock 识别的模型运行时进程")
	}
	if runtime.GOOS == "windows" {
		return bgexec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F").Run()
	}
	return bgexec.Command("kill", "-TERM", strconv.Itoa(pid)).Run()
}

func isManagedRuntimeCommand(command string) bool {
	text := strings.ToLower(command)
	markers := []string{"llama-server", "llama-cli", "comfyui", "main.py", "mlx_lm", "mlx-vlm", "mlx_vlm"}
	for _, marker := range markers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func windowsProcesses() ([]ProcessInfo, error) {
	out, err := bgexec.Command("powershell", "-NoProfile", "-Command", "Get-CimInstance Win32_Process | Select-Object ProcessId,Name,CommandLine | ConvertTo-Csv -NoTypeInformation").Output()
	if err != nil {
		return nil, fmt.Errorf("读取 Windows 后台运行时失败：%w", err)
	}
	items := make([]ProcessInfo, 0)
	for _, line := range strings.Split(string(out), "\n")[1:] {
		parts := strings.Split(line, ",")
		if len(parts) < 3 {
			continue
		}
		pid, err := strconv.Atoi(strings.Trim(parts[0], "\" \r"))
		if err != nil || pid == os.Getpid() {
			continue
		}
		name := strings.Trim(parts[1], "\" \r")
		command := strings.Trim(strings.Join(parts[2:], ","), "\" \r")
		if isManagedRuntimeCommand(name + " " + command) {
			items = append(items, ProcessInfo{PID: pid, Name: name, Command: command, Managed: true})
		}
	}
	return items, nil
}
