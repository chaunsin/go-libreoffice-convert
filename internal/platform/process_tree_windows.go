// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package platform

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"net"
	"os/exec"
	"slices"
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
	processQueryLimited     = 0x1000
	processVMRead           = 0x0010
)

var (
	kernel            = syscall.NewLazyDLL("kernel32.dll")
	createJob         = kernel.NewProc("CreateJobObjectW")
	setJobInformation = kernel.NewProc("SetInformationJobObject")
	assignJob         = kernel.NewProc("AssignProcessToJobObject")
	queryJob          = kernel.NewProc("QueryInformationJobObject")
	isProcessInJob    = kernel.NewProc("IsProcessInJob")
	threadFirst       = kernel.NewProc("Thread32First")
	threadNext        = kernel.NewProc("Thread32Next")
	openThread        = kernel.NewProc("OpenThread")
	resumeThread      = kernel.NewProc("ResumeThread")
	memoryInfo        = kernel.NewProc("K32GetProcessMemoryInfo")
	extendedTCPTable  = syscall.NewLazyDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")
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

// VerifyTCPPeer verifies the server of this established IPv4 connection. An
// occupied port alone is insufficient: the listener may belong to another
// process. The caller must use this same connection for the UNO request.
func (t *ProcessTree) VerifyTCPPeer(conn net.Conn) error {
	pid, err := tcpPeerPID(conn)
	if err != nil {
		return err
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if t.job == 0 {
		return errors.New("process job has closed")
	}

	process, err := syscall.OpenProcess(processQueryLimited, false, pid)
	if err != nil {
		return fmt.Errorf("open TCP peer process: %w", err)
	}

	defer func() { _ = syscall.CloseHandle(process) }()

	var member uint32
	if ok, _, err := isProcessInJob.Call(uintptr(process), uintptr(t.job), uintptr(unsafe.Pointer(&member))); ok == 0 {
		return fmt.Errorf("query TCP peer process job: %w", err)
	}

	if member == 0 {
		return fmt.Errorf("TCP peer process %d is outside the owned job", pid)
	}
	return nil
}

func tcpPeerPID(conn net.Conn) (uint32, error) {
	client, clientOK := conn.LocalAddr().(*net.TCPAddr)

	server, serverOK := conn.RemoteAddr().(*net.TCPAddr)
	if !clientOK || !serverOK {
		return 0, errors.New("TCP peer ownership requires a TCP connection")
	}

	clientIP, serverIP := client.IP.To4(), server.IP.To4()
	if clientIP == nil || serverIP == nil {
		return 0, errors.New("TCP peer ownership requires an IPv4 connection")
	}

	// GetExtendedTcpTable returns a DWORD count followed by rows in the
	// MIB_TCPROW_OWNER_PID layout. Addresses and low 16 port bits are in
	// network byte order. Use the established connection's reversed tuple
	// to match the server-side row, including the client's ephemeral port.
	const (
		ownerPIDConnections = 4
		stateEstablished    = 5
		rowWords            = 6
		tableAttempts       = 3
	)

	var (
		size  uint32
		table []uint32
	)
	for range tableAttempts {
		status, _, _ := extendedTCPTable.Call(
			uintptr(unsafe.Pointer(unsafe.SliceData(table))), uintptr(unsafe.Pointer(&size)),
			0, syscall.AF_INET, ownerPIDConnections, 0,
		)

		switch syscall.Errno(status) {
		case 0:
			if len(table) == 0 || uint64(table[0]) > uint64((len(table)-1)/rowWords) {
				return 0, errors.New("invalid TCP ownership table")
			}

			for row := range slices.Chunk(table[1:1+int(table[0])*rowWords], rowWords) {
				if row[0] == stateEstablished &&
					row[1] == binary.NativeEndian.Uint32(serverIP) &&
					row[2]&0xffff == uint32(bits.ReverseBytes16(server.AddrPort().Port())) &&
					row[3] == binary.NativeEndian.Uint32(clientIP) &&
					row[4]&0xffff == uint32(bits.ReverseBytes16(client.AddrPort().Port())) {
					return row[5], nil
				}
			}
			return 0, errors.New("TCP peer is missing from the ownership table")
		case syscall.ERROR_INSUFFICIENT_BUFFER:
			table = make([]uint32, (uint64(size)+3)/4)
		default:
			return 0, fmt.Errorf("query TCP ownership table: %w", syscall.Errno(status))
		}
	}
	return 0, errors.New("TCP ownership table size changed during lookup")
}

func joinJob(job uintptr, pid uint32) error {
	process, err := syscall.OpenProcess(processSetQuota|processTerminate, false, pid)
	if err != nil {
		return fmt.Errorf("open suspended process: %w", err)
	}
	defer func() { _ = syscall.CloseHandle(process) }()

	if ok, _, assignErr := assignJob.Call(job, uintptr(process)); ok == 0 {
		return fmt.Errorf("assign suspended process to job: %w", assignErr)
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

			count, _, resumeErr := resumeThread.Call(thread)
			_ = syscall.CloseHandle(syscall.Handle(thread))

			if count == 0xffffffff {
				return fmt.Errorf("resume primary thread: %w", resumeErr)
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
