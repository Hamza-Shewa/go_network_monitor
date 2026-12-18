package telemetry

import (
	"errors"
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modpdh  = windows.NewLazySystemDLL("pdh.dll")
	moddxgi = windows.NewLazySystemDLL("dxgi.dll")

	procPdhOpenQuery                = modpdh.NewProc("PdhOpenQueryW")
	procPdhCloseQuery               = modpdh.NewProc("PdhCloseQuery")
	procPdhAddEnglishCounter        = modpdh.NewProc("PdhAddEnglishCounterW")
	procPdhCollectQueryData         = modpdh.NewProc("PdhCollectQueryData")
	procPdhGetFormattedCounterArray = modpdh.NewProc("PdhGetFormattedCounterArrayW")
	procCreateDXGIFactory1          = moddxgi.NewProc("CreateDXGIFactory1")
)

const (
	pdhMoreData          = 0x800007D2
	pdhFmtDouble         = 0x00000200
	pdhFmtNoCap100       = 0x00008000
	pdhCStatusValidData  = 0x00000000
	pdhCStatusNewData    = 0x00000001
	dxgiErrorNotFound    = 0x887A0002
	dxgiAdapterSoftware  = 2
	vtblRelease          = 2
	vtblEnumAdapters1    = 12
	vtblAdapterGetDesc1  = 10
	gpuEngineCounter     = `\GPU Engine(*)\Utilization Percentage`
	gpuDedicatedCounter  = `\GPU Adapter Memory(*)\Dedicated Usage`
	maxCounterArrayBytes = 16 << 20
)

var iidDXGIFactory1 = windows.GUID{
	Data1: 0x770aae78, Data2: 0xf26f, Data3: 0x4dba,
	Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87},
}

// GPUReader reads the primary graphics card through performance counters. The
// query stays open because utilization is measured between two reads.
type GPUReader struct {
	adapter gpuAdapter
	query   windows.Handle
	engines windows.Handle
	memory  windows.Handle
}

// NewGPUReader returns an error when the machine has no graphics card or does
// not offer the counters.
func NewGPUReader() (*GPUReader, error) {
	adapters, err := listGPUAdapters()
	if err != nil {
		return nil, fmt.Errorf("list graphics cards: %w", err)
	}
	adapter, ok := primaryGPU(adapters)
	if !ok {
		return nil, errors.New("no graphics card found")
	}

	r := &GPUReader{adapter: adapter}
	if err := procPdhOpenQuery.Find(); err != nil {
		return nil, err
	}
	if status, _, _ := procPdhOpenQuery.Call(0, 0, uintptr(unsafe.Pointer(&r.query))); status != 0 {
		return nil, fmt.Errorf("PdhOpenQuery: 0x%08x", uint32(status))
	}
	if r.engines, err = r.addCounter(gpuEngineCounter); err != nil {
		r.Close()
		return nil, err
	}
	if r.memory, err = r.addCounter(gpuDedicatedCounter); err != nil {
		r.Close()
		return nil, err
	}
	// The first read only sets the starting point for utilization.
	procPdhCollectQueryData.Call(uintptr(r.query))

	return r, nil
}

func (r *GPUReader) Close() {
	if r.query != 0 {
		procPdhCloseQuery.Call(uintptr(r.query))
		r.query = 0
	}
}

func (r *GPUReader) Read() (gpuUsage, bool) {
	if r.query == 0 {
		return gpuUsage{}, false
	}
	if status, _, _ := procPdhCollectQueryData.Call(uintptr(r.query)); status != 0 {
		return gpuUsage{}, false
	}
	memory, err := counterArray(r.memory)
	if err != nil {
		return gpuUsage{}, false
	}
	// Utilization can be missing for one read, for example right after start.
	engines, _ := counterArray(r.engines)

	return gpuUsage{
		Name:             r.adapter.Name,
		Percent:          busiestEngine(engines, r.adapter.LUID),
		MemoryUsedBytes:  adapterMemoryUsed(memory, r.adapter.LUID),
		MemoryTotalBytes: r.adapter.MemoryBytes,
	}, true
}

func (r *GPUReader) addCounter(path string) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var counter windows.Handle
	status, _, _ := procPdhAddEnglishCounter.Call(uintptr(r.query), uintptr(unsafe.Pointer(name)), 0, uintptr(unsafe.Pointer(&counter)))
	if status != 0 {
		return 0, fmt.Errorf("add counter %s: 0x%08x", path, uint32(status))
	}
	return counter, nil
}

// pdhCounterValueItem is PDH_FMT_COUNTERVALUE_ITEM_W with a double value.
type pdhCounterValueItem struct {
	name   *uint16
	status uint32
	value  float64
}

func counterArray(counter windows.Handle) ([]counterValue, error) {
	const format = pdhFmtDouble | pdhFmtNoCap100

	// The set of processes can grow between the size call and the read.
	for range 4 {
		var size, count uint32
		status, _, _ := procPdhGetFormattedCounterArray.Call(uintptr(counter), format, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), 0)
		if uint32(status) != pdhMoreData {
			return nil, fmt.Errorf("size counter array: 0x%08x", uint32(status))
		}
		if size == 0 || size > maxCounterArrayBytes {
			return nil, fmt.Errorf("counter array of %d bytes", size)
		}

		// Allocated as items so that the buffer has their alignment. Names
		// follow the items in the same buffer.
		itemSize := uint32(unsafe.Sizeof(pdhCounterValueItem{}))
		buffer := make([]pdhCounterValueItem, (size+itemSize-1)/itemSize)
		status, _, _ = procPdhGetFormattedCounterArray.Call(uintptr(counter), format, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&buffer[0])))
		if uint32(status) == pdhMoreData {
			continue
		}
		if status != 0 {
			return nil, fmt.Errorf("read counter array: 0x%08x", uint32(status))
		}

		values := make([]counterValue, 0, count)
		for _, item := range buffer[:count] {
			if item.status == pdhCStatusValidData || item.status == pdhCStatusNewData {
				values = append(values, counterValue{Instance: windows.UTF16PtrToString(item.name), Value: item.value})
			}
		}
		return values, nil
	}
	return nil, errors.New("counter array kept growing")
}

// dxgiAdapterDesc1 is DXGI_ADAPTER_DESC1.
type dxgiAdapterDesc1 struct {
	description           [128]uint16
	vendorID              uint32
	deviceID              uint32
	subSysID              uint32
	revision              uint32
	dedicatedVideoMemory  uintptr
	dedicatedSystemMemory uintptr
	sharedSystemMemory    uintptr
	luid                  windows.LUID
	flags                 uint32
}

// comObject is a COM interface pointer: its first field points to the method
// table.
type comObject struct {
	vtbl *[16]uintptr
}

// uintptrescapes keeps the addresses in args valid: a growing stack moves the
// variables on it, also in the middle of a call.
//
//go:uintptrescapes
func (o *comObject) call(method int, args ...uintptr) uint32 {
	result, _, _ := syscall.SyscallN(o.vtbl[method], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return uint32(result)
}

func (o *comObject) release() { o.call(vtblRelease) }

func listGPUAdapters() ([]gpuAdapter, error) {
	if err := procCreateDXGIFactory1.Find(); err != nil {
		return nil, err
	}
	var factory *comObject
	if hr, _, _ := procCreateDXGIFactory1.Call(uintptr(unsafe.Pointer(&iidDXGIFactory1)), uintptr(unsafe.Pointer(&factory))); hr != 0 {
		return nil, fmt.Errorf("CreateDXGIFactory1: 0x%08x", uint32(hr))
	}
	defer factory.release()

	var adapters []gpuAdapter
	for index := uintptr(0); ; index++ {
		var adapter *comObject
		hr := factory.call(vtblEnumAdapters1, index, uintptr(unsafe.Pointer(&adapter)))
		if hr == dxgiErrorNotFound {
			return adapters, nil
		}
		if hr != 0 {
			return nil, fmt.Errorf("EnumAdapters1: 0x%08x", hr)
		}
		var desc dxgiAdapterDesc1
		hr = adapter.call(vtblAdapterGetDesc1, uintptr(unsafe.Pointer(&desc)))
		adapter.release()
		if hr != 0 {
			return nil, fmt.Errorf("GetDesc1: 0x%08x", hr)
		}
		if desc.flags&dxgiAdapterSoftware != 0 {
			continue
		}
		adapters = append(adapters, gpuAdapter{
			LUID:        formatLUID(uint32(desc.luid.HighPart), desc.luid.LowPart),
			Name:        windows.UTF16ToString(desc.description[:]),
			MemoryBytes: uint64(desc.dedicatedVideoMemory),
		})
	}
}
