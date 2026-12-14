//go:build windows

package qemu

import (
	"errors"
	"fmt"
	"log"
	"strconv"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32                       = windows.NewLazySystemDLL("kernel32.dll")
	procSetProcessInformation      = kernel32.NewProc("SetProcessInformation")
	procSetThreadInformation       = kernel32.NewProc("SetThreadInformation")
	procSetThreadSelectedCpuSets   = kernel32.NewProc("SetThreadSelectedCpuSets")
	procGetSystemCpuSetInformation = kernel32.NewProc("GetSystemCpuSetInformation")
	procSetThreadPriority          = kernel32.NewProc("SetThreadPriority")
	procSetPriorityClass           = kernel32.NewProc("SetPriorityClass")
	procGetThreadTimes             = kernel32.NewProc("GetThreadTimes")
	procGetProcessIdOfThread       = kernel32.NewProc("GetProcessIdOfThread")
)

const (
	// ProcessPowerThrottling of PROCESS_INFORMATION_CLASS and
	// ThreadPowerThrottling of THREAD_INFORMATION_CLASS
	processPowerThrottling = 4
	threadPowerThrottling  = 3
	// PROCESS_POWER_THROTTLING_* and THREAD_POWER_THROTTLING_*
	throttleExecutionSpeed = 0x1
	throttleIgnoreTimerRes = 0x4
	aboveNormalPriority    = 0x8000
	threadPriorityLowest   = -2
	threadSetInformation   = 0x0020
	threadSetLimitedInfo   = 0x0400
	threadQueryLimitedInfo = 0x0800
	processSetInformation  = 0x0200
)

// PowerSupported reports whether pvm schedules VMs by load on this host.
func PowerSupported() bool { return true }

// keepFullSpeed takes qemu out of Windows' power throttling (EcoQoS)
// as soon as it starts. Windows decides for itself to throttle a process
// without a window, and it did so to qemu: Xpra's jpeg encoder took 29
// ms a frame instead of 20 in an idle WHPX VM. ApplyPower takes over once
// the vCPU threads are known. A failure only costs that speed, so it is
// logged.
func keepFullSpeed(pid int) {
	if err := setProcessThrottling(pid, throttleExecutionSpeed, 0); err != nil {
		log.Printf("qemu: pid %d stays under power throttling: %v", pid, err)
	}
}

type throttlingState struct{ Version, ControlMask, StateMask uint32 }

func setProcessThrottling(pid int, control, state uint32) error {
	h, err := windows.OpenProcess(processSetInformation, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	s := throttlingState{1, control, state}
	if r, _, err := procSetProcessInformation.Call(uintptr(h), processPowerThrottling, uintptr(unsafe.Pointer(&s)), unsafe.Sizeof(s)); r == 0 {
		return fmt.Errorf("SetProcessInformation: %w", err)
	}
	return nil
}

// HostCPUs reads the host's logical processors by efficiency class.
func HostCPUs() (HostCores, error) {
	var n uint32
	procGetSystemCpuSetInformation.Call(0, 0, uintptr(unsafe.Pointer(&n)), 0, 0)
	if n == 0 {
		return HostCores{}, errors.New("GetSystemCpuSetInformation returned no size")
	}
	buf := make([]byte, n)
	if r, _, err := procGetSystemCpuSetInformation.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(n), uintptr(unsafe.Pointer(&n)), 0, 0); r == 0 {
		return HostCores{}, fmt.Errorf("GetSystemCpuSetInformation: %w", err)
	}
	type cpu struct {
		id    uint32
		class byte
	}
	var cpus []cpu
	top := byte(0)
	// SYSTEM_CPU_SET_INFORMATION: Size (4), Type (4), then CpuSet: Id (4),
	// Group (2), LogicalProcessorIndex, CoreIndex, LastLevelCacheIndex,
	// NumaNodeIndex, EfficiencyClass (1 each)
	for off := 0; off+20 <= int(n); {
		size := int(*(*uint32)(unsafe.Pointer(&buf[off])))
		if size < 20 || off+size > int(n) {
			break
		}
		c := cpu{id: *(*uint32)(unsafe.Pointer(&buf[off+8])), class: buf[off+18]}
		cpus = append(cpus, c)
		top = max(top, c.class)
		off += size
	}
	var h HostCores
	for _, c := range cpus {
		if c.class == top {
			h.Perf = append(h.Perf, c.id)
		} else {
			h.Eff = append(h.Eff, c.id)
		}
	}
	return h, nil
}

// ApplyPower schedules qemu pid for mode. The process runs above normal
// priority and its vCPU threads at lowest within it, so qemu's I/O
// threads, which carry the guest's disk, network, console and the
// streams of pvm app and pvm ssh, run ahead of the vCPUs and of the
// host's ordinary programs, and the vCPUs run with those programs. In
// eco the vCPUs move to the efficiency cores under power throttling and
// qemu's 1 ms timer resolution is ignored; perf moves them to the
// performance cores; full leaves them anywhere. tids may be empty while
// the vCPU threads are not known yet.
func ApplyPower(pid int, started string, tids []int, mode PowerMode, cores HostCores) error {
	// One handle, opened only if the process is the qemu that was
	// recorded (its creation time), and held while pvm changes it, so
	// that a PID Windows handed to another process is never touched.
	h, err := windows.OpenProcess(processSetInformation|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return err
	}
	if strconv.FormatInt(creation.Nanoseconds(), 10) != started {
		return fmt.Errorf("process %d is no longer the qemu that was started", pid)
	}
	var errs []error
	// the class rises only with the vCPUs lowered in it, or they would
	// run above the host's programs
	if len(tids) > 0 {
		if r, _, err := procSetPriorityClass.Call(uintptr(h), aboveNormalPriority); r == 0 {
			errs = append(errs, fmt.Errorf("SetPriorityClass: %w", err))
		}
	}
	timer := uint32(0)
	if mode == PowerEco {
		timer = throttleIgnoreTimerRes
	}
	s := throttlingState{1, throttleExecutionSpeed | throttleIgnoreTimerRes, timer}
	if r, _, err := procSetProcessInformation.Call(uintptr(h), processPowerThrottling, uintptr(unsafe.Pointer(&s)), unsafe.Sizeof(s)); r == 0 {
		errs = append(errs, fmt.Errorf("SetProcessInformation: %w", err))
	}
	sets := cores.cpuSetsFor(mode, len(tids))
	eco := uint32(0)
	if mode == PowerEco {
		eco = throttleExecutionSpeed
	}
	for _, tid := range tids {
		if err := setVCPUThread(pid, tid, sets, eco); err != nil {
			errs = append(errs, fmt.Errorf("vCPU thread %d: %w", tid, err))
		}
	}
	return errors.Join(errs...)
}

func setVCPUThread(pid, tid int, sets []uint32, eco uint32) error {
	h, err := windows.OpenThread(threadSetInformation|threadSetLimitedInfo|threadQueryLimitedInfo, false, uint32(tid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	if owner, _, _ := procGetProcessIdOfThread.Call(uintptr(h)); int(owner) != pid {
		return fmt.Errorf("thread %d is no longer one of qemu's", tid)
	}
	var p uintptr
	if len(sets) > 0 {
		p = uintptr(unsafe.Pointer(&sets[0]))
	}
	if r, _, err := procSetThreadSelectedCpuSets.Call(uintptr(h), p, uintptr(len(sets))); r == 0 {
		return fmt.Errorf("SetThreadSelectedCpuSets: %w", err)
	}
	prio := int32(threadPriorityLowest)
	if r, _, err := procSetThreadPriority.Call(uintptr(h), uintptr(prio)); r == 0 {
		return fmt.Errorf("SetThreadPriority: %w", err)
	}
	s := throttlingState{1, throttleExecutionSpeed, eco}
	if r, _, err := procSetThreadInformation.Call(uintptr(h), threadPowerThrottling, uintptr(unsafe.Pointer(&s)), unsafe.Sizeof(s)); r == 0 {
		return fmt.Errorf("SetThreadInformation: %w", err)
	}
	return nil
}

// ThreadsCPUTime is the CPU time the threads used, user and kernel.
func ThreadsCPUTime(tids []int) (time.Duration, error) {
	var total time.Duration
	for _, tid := range tids {
		h, err := windows.OpenThread(threadQueryLimitedInfo, false, uint32(tid))
		if err != nil {
			return 0, err
		}
		var c, e, k, u windows.Filetime
		r, _, err := procGetThreadTimes.Call(uintptr(h), uintptr(unsafe.Pointer(&c)), uintptr(unsafe.Pointer(&e)), uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&u)))
		windows.CloseHandle(h)
		if r == 0 {
			return 0, fmt.Errorf("GetThreadTimes: %w", err)
		}
		ticks := func(f windows.Filetime) int64 { return int64(f.HighDateTime)<<32 | int64(f.LowDateTime) }
		total += time.Duration(ticks(k)+ticks(u)) * 100
	}
	return total, nil
}
