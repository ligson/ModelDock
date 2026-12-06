//go:build !darwin || !cgo

package monitor

func platformSensors() (float64, bool, float64, bool) { return 0, false, 0, false }

func platformGPUTemperature() (float64, bool) { return 0, false }
