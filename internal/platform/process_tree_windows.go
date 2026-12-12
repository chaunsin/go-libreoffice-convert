// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package platform

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"
)

const (
	createSuspended         = 0x00000004
	jobKillOnClose          = 0x00002000
	jobExtendedLimit        = 9
	jobProcessIDs           = 3
	threadSuspendResume     = 0x0002
	processSetQuota         = 0x0100
	processTerminate        = 0x0001
	processQueryInformation = 0x0400
	processVMRead           = 0x0010
)

var (
	kernel            = syscall.NewLazyDLL("kernel32.dll")
	createJob         = kernel.NewProc("CreateJobObjectW")
	setJobInformation = kernel.NewProc("SetInformationJobObject")
	assignJob         = kernel.NewProc("AssignProcessToJobObject")
	queryJob          = kernel.NewProc("QueryInformationJobObject")
	threadFirst       = kernel.NewProc("Thread32First")
	threadNext        = kernel.NewProc("Thread32Next")
	openThread        = kernel.NewProc("OpenThread")
	resumeThread      = kernel.NewProc("ResumeThread")
	memoryInfo        = kernel.NewProc("K32GetProcessMemoryInfo")
)

type jobLimits struct {
	processTime, jobTime                                   int64
	flags                                                  uint32
	minimumWorkingSet, maximumWorkingSet                   uintptr
	activeProcesses                                        uint32
	affinity                                               uintptr
	priority, scheduling                                   uint32
	ioCounters                                             [6]uint64
	memoryLimit, jobMemoryLimit, peakMemory, peakJobMemory uintptr
}

// ProcessTree owns the Windows Job Object containing the launched process and
// its descendants. Descendants are killed when the last handle closes.
type ProcessTree struct {
	mu  sync.Mutex
	job syscall.Handle
}

// StartProcessTree starts the process suspended and assigns it before it can
// create any children, then resumes its primary thread.
func StartProcessTree(cmd *exec.Cmd) (*ProcessTree, error) {
	handle, _, callErr := createJob.Call(0, 0)
	if handle == 0 {
		return nil, fmt.Errorf("create process job: %w", callErr)
	}

	tree := &ProcessTree{job: syscall.Handle(handle)}
	limits := jobLimits{flags: jobKillOnClose}
	if ok, _, err := setJobInformation.Call(
		handle, jobExtendedLimit, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits),
	); ok == 0 {
		return nil, errors.Join(fmt.Errorf("configure process job: %w", err), tree.Close())
	}

	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= createSuspended
	if err := cmd.Start(); err != nil {
		return nil, errors.Join(err, tree.Close())
	}
	pid := uint32(cmd.Process.Pid) //nolint:gosec // Windows process IDs are DWORDs.
	if err := joinJob(handle, pid); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, errors.Join(err, tree.Close())
	}
	return tree, nil
}

// Close forcefully reaps the owned tree, including children of an exited
// launcher. It is safe to call from both the waiter and shutdown.
func (t *ProcessTree) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.job == 0 {
		return nil
	}
	if err := syscall.CloseHandle(t.job); err != nil {
		return fmt.Errorf("close process job: %w", err)
	}
	t.job = 0
	return nil
}

// ResidentBytes sums the working sets sampled from the current job members.
func (t *ProcessTree) ResidentBytes(ctx context.Context) (int64, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.job == 0 {
		return 0, errors.New("process job has closed")
	}
	var members struct {
		assigned, count uint32
		pid             [128]uintptr
	}
	if ok, _, err := queryJob.Call(uintptr(t.job), jobProcessIDs,
		uintptr(unsafe.Pointer(&members)), unsafe.Sizeof(members), 0); ok == 0 {
		return 0, fmt.Errorf("enumerate process job: %w", err)
	}
	var total int64
	for _, pid := range members.pid[:members.count] {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		bytes, err := workingSet(uint32(pid)) //nolint:gosec // Job-list process IDs are DWORDs.
		if err != nil {
			return 0, err
		}
		total += bytes
	}
	return total, nil
}

func joinJob(job uintptr, pid uint32) error {
	process, err := syscall.OpenProcess(processSetQuota|processTerminate, false, pid)
	if err != nil {
		return fmt.Errorf("open suspended process: %w", err)
	}
	defer func() { _ = syscall.CloseHandle(process) }()
	if ok, _, err := assignJob.Call(job, uintptr(process)); ok == 0 {
		return fmt.Errorf("assign suspended process to job: %w", err)
	}

	// os/exec closes the thread handle returned by CreateProcess. A suspended
	// process has exactly one primary thread, which we reopen for ResumeThread.
	snapshot, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return fmt.Errorf("snapshot suspended thread: %w", err)
	}
	defer func() { _ = syscall.CloseHandle(snapshot) }()
	entry := [7]uint32{7 * 4}
	procedure := threadFirst
	for {
		ok, _, err := procedure.Call(uintptr(snapshot), uintptr(unsafe.Pointer(&entry)))
		if ok == 0 {
			return fmt.Errorf("find primary thread for process %d: %w", pid, err)
		}
		if entry[3] == pid {
			thread, _, err := openThread.Call(threadSuspendResume, 0, uintptr(entry[2]))
			if thread == 0 {
				return fmt.Errorf("open primary thread: %w", err)
			}
			defer func() { _ = syscall.CloseHandle(syscall.Handle(thread)) }()
			count, _, err := resumeThread.Call(thread)
			if count == 0xffffffff {
				return fmt.Errorf("resume primary thread: %w", err)
			}
			return nil
		}
		procedure = threadNext
	}
}

func workingSet(pid uint32) (int64, error) {
	handle, err := syscall.OpenProcess(processQueryInformation|processVMRead, false, pid)
	if err != nil {
		// An exited member can disappear between the job snapshot and open.
		if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.Errno(87)) {
			return 0, nil
		}
		return 0, fmt.Errorf("open process for RSS: %w", err)
	}
	defer func() { _ = syscall.CloseHandle(handle) }()
	var counters struct {
		size, pageFaults           uint32
		peakWorkingSet, workingSet uintptr
		quota                      [4]uintptr
		pagefile, peakPagefile     uintptr
	}
	counters.size = uint32(unsafe.Sizeof(counters))
	if ok, _, err := memoryInfo.Call(uintptr(handle), uintptr(unsafe.Pointer(&counters)),
		uintptr(counters.size)); ok == 0 {
		return 0, fmt.Errorf("sample working set: %w", err)
	}
	return int64(counters.workingSet), nil //nolint:gosec // Windows user-mode working sets fit in int64.
}
