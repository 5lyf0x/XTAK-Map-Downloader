//go:build windows && amd64

package main

// Direct Windows Portable Devices COM adapter, x64 ABI. Calls are synchronous
// on a COM-initialized OS thread. No Explorer asynchronous CopyHere operations.
// ABI references: PortableDeviceApi.h, PortableDeviceTypes.h, PortableDevice.h,
// Microsoft Windows SDK; IStream from objidl.h.
import (
	"fmt"
	"io"
	"runtime"
	"syscall"
	"unsafe"
)

var ole = syscall.NewLazyDLL("ole32.dll")

type com uintptr
type guid = syscall.GUID
type propertyKey struct {
	G guid
	P uint32
}

func g(s string) guid {
	var out guid
	p, _ := syscall.UTF16PtrFromString("{" + s + "}")
	hr, _, _ := ole.NewProc("CLSIDFromString").Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&out)))
	if int32(hr) < 0 {
		panic("invalid WPD GUID")
	}
	return out
}

var (
	objectGUID      = g("ef6b490d-5cd8-437a-affc-da8b60ee4a3c")
	storageGUID     = g("01a3057a-74d6-4e80-bea7-dc4c212ce50a")
	clientGUID      = g("204d9f0c-2292-4080-9f42-40664e70f859")
	folderGUID      = g("27e2e392-a111-48e0-ab0c-e17705a05f85")
	fileGUID        = g("0085e0a6-8d34-45d7-bc5c-447e59c73d48")
	storageTypeGUID = g("23f05bbc-15de-4c2a-a55b-a9af5ce412ef")
	categoryKey     = propertyKey{g("8f052d93-abca-4fc5-a5ac-b01df4dbe598"), 2}
	resourceKey     = propertyKey{g("e81e79be-34f0-41bf-b53f-f1a06ae87842"), 0}
	formatFolder    = g("30010000-ae6c-4804-98ba-c57b46965fe7")
	formatFile      = g("30000000-ae6c-4804-98ba-c57b46965fe7")
)

func hrError(hr uintptr) error {
	if int32(hr) < 0 {
		return fmt.Errorf("WPD error 0x%08X (unlock device, select File transfer, check USB connection)", uint32(hr))
	}
	return nil
}

//go:uintptrescapes
func (c com) invoke(index int, args ...uintptr) (uintptr, error) {
	if c == 0 {
		return 0, fmt.Errorf("missing COM interface")
	}
	vt := *(*uintptr)(unsafe.Pointer(uintptr(c)))
	fn := *(*uintptr)(unsafe.Pointer(vt + uintptr(index)*8))
	argv := append([]uintptr{uintptr(c)}, args...)
	hr, _, _ := syscall.SyscallN(fn, argv...)
	return hr, hrError(hr)
}

//go:uintptrescapes
func (c com) call(index int, args ...uintptr) error { _, e := c.invoke(index, args...); return e }
func (c com) close() {
	if c != 0 {
		_, _ = c.invoke(2)
	}
}
func comNew(cls, iid string) (com, error) {
	c, i := g(cls), g(iid)
	var out com
	hr, _, _ := ole.NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(&c)), 0, 1, uintptr(unsafe.Pointer(&i)), uintptr(unsafe.Pointer(&out)))
	if e := hrError(hr); e != nil {
		return 0, e
	}
	if out == 0 {
		return 0, fmt.Errorf("empty COM interface")
	}
	return out, nil
}
func comThread(fn func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := ole.NewProc("CoInitializeEx").Call(0, 0)
	if e := hrError(hr); e != nil {
		return e
	}
	defer ole.NewProc("CoUninitialize").Call()
	return fn()
}
func ws(s string) *uint16 {
	p, e := syscall.UTF16PtrFromString(s)
	if e != nil {
		return nil
	}
	return p
}
func takeString(p *uint16) string {
	if p == nil {
		return ""
	}
	defer ole.NewProc("CoTaskMemFree").Call(uintptr(unsafe.Pointer(p)))
	v := []uint16{}
	for i := 0; i < 32768; i++ {
		u := *(*uint16)(unsafe.Add(unsafe.Pointer(p), i*2))
		if u == 0 {
			break
		}
		v = append(v, u)
	}
	return syscall.UTF16ToString(v)
}
func values() (com, error) {
	return comNew("0c15d503-d017-47ce-9016-7b3f978721cc", "6848f6f2-3155-4f86-b6f5-263eeeab3143")
}
func (c com) setStr(k propertyKey, v string) error {
	p := ws(v)
	if p == nil {
		return fmt.Errorf("invalid WPD string")
	}
	return c.call(7, uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(p)))
}
func (c com) str(k propertyKey) string {
	var p *uint16
	if c.call(8, uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&p))) != nil {
		return ""
	}
	return takeString(p)
}
func (c com) setU32(k propertyKey, v uint32) error {
	return c.call(9, uintptr(unsafe.Pointer(&k)), uintptr(v))
}
func (c com) setU64(k propertyKey, v uint64) error {
	return c.call(13, uintptr(unsafe.Pointer(&k)), uintptr(v))
}
func (c com) u64(k propertyKey) (uint64, error) {
	var v uint64
	e := c.call(14, uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&v)))
	return v, e
}
func (c com) setGUID(k propertyKey, v guid) error {
	return c.call(27, uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&v)))
}
func (c com) getGUID(k propertyKey) guid {
	var v guid
	_ = c.call(28, uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&v)))
	return v
}
func portableDevices() (out []PortableDevice, err error) {
	out = []PortableDevice{}
	if !portableMu.TryLock() {
		return out, fmt.Errorf("Android device busy; retry shortly")
	}
	defer portableMu.Unlock()
	err = comThread(func() error {
		m, e := comNew("0af10cec-2ecd-4b92-9581-34f6ae0637f3", "a1567595-4c2f-4574-a6fa-ecef917b9a40")
		if e != nil {
			return e
		}
		defer m.close()
		if e = m.call(4); e != nil {
			return e
		}
		var n uint32
		if e = m.call(3, 0, uintptr(unsafe.Pointer(&n))); e != nil {
			return e
		}
		if n == 0 {
			return nil
		}
		if n > 256 {
			return fmt.Errorf("too many portable devices")
		}
		ids := make([]*uint16, n)
		if e = m.call(3, uintptr(unsafe.Pointer(&ids[0])), uintptr(unsafe.Pointer(&n))); e != nil {
			for _, p := range ids {
				_ = takeString(p)
			}
			return e
		}
		for _, p := range ids {
			if p == nil {
				continue
			}
			id := takeString(p)
			var l uint32
			name := "Portable device"
			w := ws(id)
			if m.call(5, uintptr(unsafe.Pointer(w)), 0, uintptr(unsafe.Pointer(&l))) == nil && l > 0 && l < 32768 {
				b := make([]uint16, l)
				if m.call(5, uintptr(unsafe.Pointer(w)), uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&l))) == nil {
					name = syscall.UTF16ToString(b)
				}
			}
			out = append(out, PortableDevice{id, name})
		}
		return nil
	})
	return
}

type wpdStore struct{ dev, content, props, resources com }

func withPortable(id string, fn func(portableStore) error) error {
	return comThread(func() error {
		d, e := comNew("728a21c5-3d9e-48d7-9810-864848f0f404", "625e2df8-6392-4cf0-9ad1-3cfa5f17775c")
		if e != nil {
			return e
		}
		defer d.close()
		v, e := values()
		if e != nil {
			return e
		}
		defer v.close()
		if e = v.setStr(propertyKey{clientGUID, 2}, "XTAK VEIL Maps Downloader"); e != nil {
			return e
		}
		for i, n := range []uint32{1, 0, 5} {
			if e = v.setU32(propertyKey{clientGUID, uint32(i + 3)}, n); e != nil {
				return e
			}
		}
		if e = v.setU32(propertyKey{clientGUID, 9}, 0xc0000000); e != nil {
			return e
		}
		w := ws(id)
		if w == nil {
			return fmt.Errorf("invalid portable device ID")
		}
		if e = d.call(3, uintptr(unsafe.Pointer(w)), uintptr(v)); e != nil {
			return e
		}
		defer d.call(8)
		s := &wpdStore{dev: d}
		if e = d.call(5, uintptr(unsafe.Pointer(&s.content))); e != nil {
			return e
		}
		defer s.content.close()
		if e = s.content.call(4, uintptr(unsafe.Pointer(&s.props))); e != nil {
			return e
		}
		defer s.props.close()
		if e = s.content.call(5, uintptr(unsafe.Pointer(&s.resources))); e != nil {
			return e
		}
		defer s.resources.close()
		return fn(s)
	})
}
func (s *wpdStore) properties(id string) (com, error) {
	var v com
	w := ws(id)
	e := s.props.call(5, uintptr(unsafe.Pointer(w)), 0, uintptr(unsafe.Pointer(&v)))
	return v, e
}
func (s *wpdStore) list(parent string) ([]PortableObject, error) {
	var en com
	w := ws(parent)
	if e := s.content.call(3, 0, uintptr(unsafe.Pointer(w)), 0, uintptr(unsafe.Pointer(&en))); e != nil {
		return nil, e
	}
	defer en.close()
	out := []PortableObject{}
	for {
		var ids [32]*uint16
		var n uint32
		_, e := en.invoke(3, 32, uintptr(unsafe.Pointer(&ids[0])), uintptr(unsafe.Pointer(&n)))
		if e != nil {
			for _, p := range ids {
				_ = takeString(p)
			}
			return nil, e
		}
		if n > 32 {
			return nil, fmt.Errorf("invalid object enumeration")
		}
		if n == 0 {
			break
		}
		names := []string{}
		for _, p := range ids[:n] {
			names = append(names, takeString(p))
		}
		for _, id := range names {
			v, e := s.properties(id)
			if e != nil {
				return nil, e
			}
			name := v.str(propertyKey{objectGUID, 12})
			if name == "" {
				name = v.str(propertyKey{objectGUID, 4})
			}
			typ := v.getGUID(propertyKey{objectGUID, 7})
			storage := v.getGUID(categoryKey) == storageTypeGUID
			size, _ := v.u64(propertyKey{objectGUID, 11})
			v.close()
			if name == "" {
				if parent == "DEVICE" && !storage {
					continue
				}
				return nil, fmt.Errorf("device returned unnamed object")
			}
			out = append(out, PortableObject{id, name, typ == folderGUID || storage, storage, size})
			if len(out) > 100000 {
				return nil, fmt.Errorf("too many objects in folder")
			}
		}
	}
	return out, nil
}
func (s *wpdStore) capacity(id string) (*Capacity, uint64, error) {
	v, e := s.properties(id)
	if e != nil {
		return nil, 0, e
	}
	defer v.close()
	total, e1 := v.u64(propertyKey{storageGUID, 4})
	free, e2 := v.u64(propertyKey{storageGUID, 5})
	max, _ := v.u64(propertyKey{storageGUID, 9})
	if e1 != nil || e2 != nil {
		return nil, max, nil
	}
	return &Capacity{Total: total, Free: free}, max, nil
}
func makeObject(parent, name string, folder bool, size int64) (com, error) {
	v, e := values()
	if e != nil {
		return 0, e
	}
	ok := false
	defer func() {
		if !ok {
			v.close()
		}
	}()
	for _, x := range []struct {
		p uint32
		s string
	}{{3, parent}, {4, name}, {12, name}} {
		if e = v.setStr(propertyKey{objectGUID, x.p}, x.s); e != nil {
			return 0, e
		}
	}
	typ, fmtID := fileGUID, formatFile
	if folder {
		typ, fmtID = folderGUID, formatFolder
	}
	if e = v.setGUID(propertyKey{objectGUID, 7}, typ); e != nil {
		return 0, e
	}
	if e = v.setGUID(propertyKey{objectGUID, 6}, fmtID); e != nil {
		return 0, e
	}
	if !folder {
		if e = v.setU64(propertyKey{objectGUID, 11}, uint64(size)); e != nil {
			return 0, e
		}
	}
	ok = true
	return v, nil
}
func (s *wpdStore) mkdir(parent, name string) (string, error) {
	v, e := makeObject(parent, name, true, 0)
	if e != nil {
		return "", e
	}
	defer v.close()
	var p *uint16
	if e = s.content.call(6, uintptr(v), uintptr(unsafe.Pointer(&p))); e != nil {
		return "", e
	}
	id := takeString(p)
	if id == "" {
		return "", fmt.Errorf("folder creation returned no ID")
	}
	x, found, e := child(s, parent, name)
	if e != nil {
		return "", e
	}
	if !found || !x.Folder {
		return "", fmt.Errorf("device did not confirm folder creation")
	}
	return x.ID, nil
}

type wpdStream struct {
	c       com
	optimal uint32
}

func (s wpdStream) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	if s.optimal > 0 && uint32(len(b)) > s.optimal {
		b = b[:s.optimal]
	}
	var n uint32
	hr, e := s.c.invoke(3, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), uintptr(unsafe.Pointer(&n)))
	if n > uint32(len(b)) {
		return 0, fmt.Errorf("invalid device read length")
	}
	if e != nil {
		return int(n), e
	}
	if n == 0 || hr == 1 {
		return int(n), io.EOF
	}
	return int(n), nil
}
func (s wpdStream) Write(b []byte) (int, error) {
	total := 0
	for len(b) > 0 {
		chunk := b
		if s.optimal > 0 && uint32(len(chunk)) > s.optimal {
			chunk = chunk[:s.optimal]
		}
		var n uint32
		e := s.c.call(4, uintptr(unsafe.Pointer(&chunk[0])), uintptr(len(chunk)), uintptr(unsafe.Pointer(&n)))
		if n > uint32(len(chunk)) {
			return total, fmt.Errorf("invalid device write length")
		}
		total += int(n)
		if e != nil {
			return total, e
		}
		if n == 0 {
			return total, io.ErrShortWrite
		}
		b = b[n:]
	}
	return total, nil
}
func (s *wpdStore) put(parent, name string, r io.Reader, size int64, t *exportTracker, kind string) (string, error) {
	v, e := makeObject(parent, name, false, size)
	if e != nil {
		return "", e
	}
	defer v.close()
	var st com
	var opt uint32
	var cookie *uint16
	if e = s.content.call(7, uintptr(v), uintptr(unsafe.Pointer(&st)), uintptr(unsafe.Pointer(&opt)), uintptr(unsafe.Pointer(&cookie))); e != nil {
		return "", e
	}
	defer st.close()
	_ = takeString(cookie)
	var ds com
	iid := g("88e04db3-1012-4d64-9996-f703a950d3f4")
	if e = st.call(0, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&ds))); e != nil {
		return "", e
	}
	defer ds.close()
	n, e := t.transfer(wpdStream{st, opt}, io.LimitReader(r, size+1), kind)
	if e != nil || n != size {
		_ = ds.call(15)
		if e == nil {
			e = fmt.Errorf("source changed during device transfer")
		}
		return "", e
	}
	if e = st.call(8, 0); e != nil {
		return "", e
	}
	var p *uint16
	if e = ds.call(14, uintptr(unsafe.Pointer(&p))); e != nil {
		return "", e
	}
	id := takeString(p)
	if id == "" {
		return "", fmt.Errorf("device did not return object ID")
	}
	return id, nil
}
func (s *wpdStore) read(id string, w io.Writer, t *exportTracker, kind string) (int64, error) {
	var st com
	var opt uint32
	p := ws(id)
	if e := s.resources.call(5, uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&resourceKey)), 0, uintptr(unsafe.Pointer(&opt)), uintptr(unsafe.Pointer(&st))); e != nil {
		return 0, e
	}
	defer st.close()
	return t.transfer(w, wpdStream{st, opt}, kind)
}
func (s *wpdStore) rename(id, name string) error {
	v, e := values()
	if e != nil {
		return e
	}
	defer v.close()
	if e = v.setStr(propertyKey{objectGUID, 12}, name); e != nil {
		return e
	}
	p := ws(id)
	var result com
	e = s.props.call(6, uintptr(unsafe.Pointer(p)), uintptr(v), uintptr(unsafe.Pointer(&result)))
	defer result.close()
	if e != nil {
		return e
	} // caller verifies actual name by enumeration, never trusts S_FALSE.
	return nil
}

// PROPVARIANT x64: VARTYPE + 3 reserved shorts + 16-byte union.
type propVariant struct {
	VT       uint16
	Reserved [3]uint16
	V        [2]uintptr
}

func (s *wpdStore) remove(id string) error {
	c, e := comNew("08a99e2f-6d6d-4b80-af5a-baf2bcbe4cb9", "89b2e422-4f1b-4316-bcef-a44afea83eb3")
	if e != nil {
		return e
	}
	defer c.close()
	p := ws(id)
	v := propVariant{VT: 31, V: [2]uintptr{uintptr(unsafe.Pointer(p)), 0}}
	if e = c.call(5, uintptr(unsafe.Pointer(&v))); e != nil {
		return e
	}
	runtime.KeepAlive(p)
	var result com
	hr, e := s.content.invoke(8, 0, uintptr(c), uintptr(unsafe.Pointer(&result)))
	defer result.close()
	if e != nil {
		return e
	}
	if hr != 0 {
		return fmt.Errorf("device did not confirm deletion")
	}
	return nil
}
