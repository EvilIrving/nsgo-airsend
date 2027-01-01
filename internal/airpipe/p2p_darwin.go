//go:build darwin

package airpipe

import (
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo/apple"
)

const (
	nwP2PServicePrefix = "ap3p2p-"

	nwConnStateReady     = int32(3)
	nwConnStateFailed    = int32(4)
	nwConnStateCancelled = int32(5)

	nwListenerStateFailed    = int32(3)
	nwListenerStateCancelled = int32(4)

	nwBrowseChangeResultAdded    = uint64(0x02)
	nwBrowseChangeResultRemoved  = uint64(0x04)
	nwBrowseChangeInterfaceAdded = uint64(0x08)

	nwMaxReceiveBatch = 512 << 10
)

var (
	nwSyntheticSeq atomic.Uint32

	nwInitOnce sync.Once
	nwReady    bool

	nwQueueCreate      func(label string, attr uintptr) uintptr
	nwDispatchDataMake func(buf unsafe.Pointer, size uintptr, queue uintptr, destructor uintptr) uintptr
	nwDispatchDataMap  func(data uintptr, bufOut **byte, sizeOut *uintptr) uintptr
	nwDispatchRelease  func(obj uintptr)

	nwParamsCreateSecureTCP      func(tlsCfg, tcpCfg uintptr) uintptr
	nwParamsSetIncludeP2P        func(params uintptr, include bool)
	nwParamsCopyProtocolStack    func(params uintptr) uintptr
	nwStackCopyTransportProtocol func(stack uintptr) uintptr
	nwTCPOptionsSetNoDelay       func(opts uintptr, noDelay bool)

	nwListenerCreate                 func(params uintptr) uintptr
	nwListenerSetQueue               func(listener, queue uintptr)
	nwListenerSetAdvertiseDescriptor func(listener, desc uintptr)
	nwListenerSetNewConnHandler      func(listener uintptr, handler objc.Block)
	nwListenerSetStateHandler        func(listener uintptr, handler objc.Block)
	nwListenerStart                  func(listener uintptr)
	nwListenerCancel                 func(listener uintptr)

	nwAdvertiseCreateBonjour func(name, typ, domain string) uintptr
	nwBrowseCreateBonjour    func(typ, domain string) uintptr

	nwBrowserCreate            func(desc, params uintptr) uintptr
	nwBrowserSetQueue          func(browser, queue uintptr)
	nwBrowserSetResultsHandler func(browser uintptr, handler objc.Block)
	nwBrowserSetStateHandler   func(browser uintptr, handler objc.Block)
	nwBrowserStart             func(browser uintptr)
	nwBrowserCancel            func(browser uintptr)

	nwBrowseResultCopyEndpoint        func(res uintptr) uintptr
	nwBrowseResultGetChanges          func(oldRes, newRes uintptr) uint64
	nwBrowseResultEnumerateInterfaces func(res uintptr, enumerator objc.Block)
	nwEndpointGetBonjourName          func(ep uintptr) *byte

	nwConnectionCreate          func(endpoint, params uintptr) uintptr
	nwConnectionSetQueue        func(conn, queue uintptr)
	nwConnectionSetStateHandler func(conn uintptr, handler objc.Block)
	nwConnectionStart           func(conn uintptr)
	nwConnectionCancel          func(conn uintptr)
	nwConnectionReceive         func(conn uintptr, minIncomplete, maxLen uint32, completion objc.Block)
	nwConnectionSend            func(conn, content, ctx uintptr, isComplete bool, completion objc.Block)
	nwConnectionCopyCurrentPath func(conn uintptr) uintptr

	nwPathEnumerateInterfaces         func(path uintptr, enumerator objc.Block)
	nwPathCopyEffectiveRemoteEndpoint func(path uintptr) uintptr
	nwEndpointCopyAddressString       func(ep uintptr) *byte
	nwInterfaceGetName                func(iface uintptr) *byte
	nwFree                            func(ptr unsafe.Pointer)

	nwRetain  func(obj uintptr) uintptr
	nwRelease func(obj uintptr)

	nwCfgDisableTLS     uintptr
	nwCfgDefaultTCP     uintptr
	nwCtxDefaultStream  uintptr
)

func initAppleNetworkFramework() bool {
	nwInitOnce.Do(func() {
		sysLib, err1 := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		nwLib, err2 := purego.Dlopen("/System/Library/Frameworks/Network.framework/Network", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err1 != nil || err2 != nil || sysLib == 0 || nwLib == 0 {
			return
		}
		loadGlobalPtr := func(lib uintptr, name string) (uintptr, bool) {
			sym, err := purego.Dlsym(lib, name)
			if err != nil || sym == 0 {
				return 0, false
			}
			addr := *(*unsafe.Pointer)(unsafe.Pointer(&sym))
			val := *(*uintptr)(addr)
			return val, val != 0
		}
		var ok1, ok2, ok3 bool
		nwCfgDisableTLS, ok1 = loadGlobalPtr(nwLib, "_nw_parameters_configure_protocol_disable")
		nwCfgDefaultTCP, ok2 = loadGlobalPtr(nwLib, "_nw_parameters_configure_protocol_default_configuration")
		nwCtxDefaultStream, ok3 = loadGlobalPtr(nwLib, "_nw_content_context_default_stream")
		if !ok1 || !ok2 || !ok3 {
			return
		}

		reg := func(lib uintptr, fnPtr any, name string) bool {
			sym, err := purego.Dlsym(lib, name)
			if err != nil || sym == 0 {
				return false
			}
			purego.RegisterFunc(fnPtr, sym)
			return true
		}

		ok := reg(sysLib, &nwQueueCreate, "dispatch_queue_create") &&
			reg(sysLib, &nwDispatchDataMake, "dispatch_data_create") &&
			reg(sysLib, &nwDispatchDataMap, "dispatch_data_create_map") &&
			reg(sysLib, &nwDispatchRelease, "dispatch_release") &&
			reg(nwLib, &nwParamsCreateSecureTCP, "nw_parameters_create_secure_tcp") &&
			reg(nwLib, &nwParamsSetIncludeP2P, "nw_parameters_set_include_peer_to_peer") &&
			reg(nwLib, &nwParamsCopyProtocolStack, "nw_parameters_copy_default_protocol_stack") &&
			reg(nwLib, &nwStackCopyTransportProtocol, "nw_protocol_stack_copy_transport_protocol") &&
			reg(nwLib, &nwTCPOptionsSetNoDelay, "nw_tcp_options_set_no_delay") &&
			reg(nwLib, &nwListenerCreate, "nw_listener_create") &&
			reg(nwLib, &nwListenerSetQueue, "nw_listener_set_queue") &&
			reg(nwLib, &nwListenerSetAdvertiseDescriptor, "nw_listener_set_advertise_descriptor") &&
			reg(nwLib, &nwListenerSetNewConnHandler, "nw_listener_set_new_connection_handler") &&
			reg(nwLib, &nwListenerSetStateHandler, "nw_listener_set_state_changed_handler") &&
			reg(nwLib, &nwListenerStart, "nw_listener_start") &&
			reg(nwLib, &nwListenerCancel, "nw_listener_cancel") &&
			reg(nwLib, &nwAdvertiseCreateBonjour, "nw_advertise_descriptor_create_bonjour_service") &&
			reg(nwLib, &nwBrowseCreateBonjour, "nw_browse_descriptor_create_bonjour_service") &&
			reg(nwLib, &nwBrowserCreate, "nw_browser_create") &&
			reg(nwLib, &nwBrowserSetQueue, "nw_browser_set_queue") &&
			reg(nwLib, &nwBrowserSetResultsHandler, "nw_browser_set_browse_results_changed_handler") &&
			reg(nwLib, &nwBrowserSetStateHandler, "nw_browser_set_state_changed_handler") &&
			reg(nwLib, &nwBrowserStart, "nw_browser_start") &&
			reg(nwLib, &nwBrowserCancel, "nw_browser_cancel") &&
			reg(nwLib, &nwBrowseResultCopyEndpoint, "nw_browse_result_copy_endpoint") &&
			reg(nwLib, &nwBrowseResultGetChanges, "nw_browse_result_get_changes") &&
			reg(nwLib, &nwBrowseResultEnumerateInterfaces, "nw_browse_result_enumerate_interfaces") &&
			reg(nwLib, &nwEndpointGetBonjourName, "nw_endpoint_get_bonjour_service_name") &&
			reg(nwLib, &nwConnectionCreate, "nw_connection_create") &&
			reg(nwLib, &nwConnectionSetQueue, "nw_connection_set_queue") &&
			reg(nwLib, &nwConnectionSetStateHandler, "nw_connection_set_state_changed_handler") &&
			reg(nwLib, &nwConnectionStart, "nw_connection_start") &&
			reg(nwLib, &nwConnectionCancel, "nw_connection_cancel") &&
			reg(nwLib, &nwConnectionReceive, "nw_connection_receive") &&
			reg(nwLib, &nwConnectionSend, "nw_connection_send") &&
			reg(nwLib, &nwConnectionCopyCurrentPath, "nw_connection_copy_current_path") &&
			reg(nwLib, &nwPathEnumerateInterfaces, "nw_path_enumerate_interfaces") &&
			reg(nwLib, &nwInterfaceGetName, "nw_interface_get_name") &&
			reg(nwLib, &nwRetain, "nw_retain") &&
			reg(nwLib, &nwRelease, "nw_release")
		_ = reg(nwLib, &nwPathCopyEffectiveRemoteEndpoint, "nw_path_copy_effective_remote_endpoint")
		_ = reg(nwLib, &nwEndpointCopyAddressString, "nw_endpoint_copy_address_string")
		_ = reg(sysLib, &nwFree, "free")
		nwReady = ok
	})
	return nwReady
}

func cStringPtr(ptr *byte) string {
	if ptr == nil {
		return ""
	}
	var n int
	base := unsafe.Pointer(ptr)
	for n < 512 {
		if *(*byte)(unsafe.Add(base, n)) == 0 {
			break
		}
		n++
	}
	return string(unsafe.Slice(ptr, n))
}

func newP2PTCPParameters() uintptr {
	params := nwParamsCreateSecureTCP(nwCfgDisableTLS, nwCfgDefaultTCP)
	if params == 0 {
		return 0
	}
	nwParamsSetIncludeP2P(params, true)
	if stack := nwParamsCopyProtocolStack(params); stack != 0 {
		if tcpOpts := nwStackCopyTransportProtocol(stack); tcpOpts != 0 {
			nwTCPOptionsSetNoDelay(tcpOpts, true)
			nwRelease(tcpOpts)
		}
		nwRelease(stack)
	}
	return params
}

func isAppleDirectP2PInterfaceName(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	return strings.HasPrefix(low, "awdl") || strings.HasPrefix(low, "llw")
}

// p2pBridge activates Apple Wireless Direct Link (awdl0 / llw0) high-bandwidth peer-to-peer Wi-Fi
// via Network.framework (include_peer_to_peer = true) alongside the standard LAN/Overlay Bus so nearby
// iPhones, iPads, and Macs stream multi-GB 4K videos directly at 60-100+ MiB/s without router relay.
type p2pBridge struct {
	bus      *Bus
	selfName string
	queue    uintptr

	mu           sync.Mutex
	closed       bool
	listener     uintptr
	browser      uintptr
	newConnBlk   objc.Block
	lnStateBlk   objc.Block
	browseResBlk objc.Block
	brStateBlk   objc.Block
	dialingNames map[string]time.Time
	knownPeers   map[string]uintptr // retained nw_endpoint_t for instant RoamNow re-dial
}

func startPlatformP2P(b *Bus) *p2pBridge {
	if b == nil || !initAppleNetworkFramework() {
		return nil
	}
	q := nwQueueCreate("work.onecat.airsend.awdl", 0)
	if q == 0 {
		return nil
	}
	br := &p2pBridge{
		bus:          b,
		selfName:     nwP2PServicePrefix + RandomHex(6),
		queue:        q,
		dialingNames: map[string]time.Time{},
		knownPeers:   map[string]uintptr{},
	}
	if !br.startListener() {
		nwDispatchRelease(q)
		return nil
	}
	br.startBrowser()
	return br
}

func (br *p2pBridge) startListener() bool {
	params := newP2PTCPParameters()
	if params == 0 {
		return false
	}
	ln := nwListenerCreate(params)
	nwRelease(params)
	if ln == 0 {
		return false
	}
	adv := nwAdvertiseCreateBonjour(br.selfName, BonjourService, "local.")
	if adv == 0 {
		nwRelease(ln)
		return false
	}
	nwListenerSetAdvertiseDescriptor(ln, adv)
	nwRelease(adv)
	nwListenerSetQueue(ln, br.queue)

	newConnBlk := apple.NewBlock(func(_ objc.Block, conn uintptr) {
		if conn == 0 {
			return
		}
		nwRetain(conn)
		go br.acceptInboundNWConn(conn)
	})
	var lnStateBlk objc.Block
	lnStateBlk = apple.NewBlock(func(_ objc.Block, state int32, _ uintptr) {
		if state == nwListenerStateCancelled {
			newConnBlk.Release()
			lnStateBlk.Release()
			nwRelease(ln)
		} else if state == nwListenerStateFailed {
			nwListenerCancel(ln)
		}
	})

	br.mu.Lock()
	br.listener = ln
	br.newConnBlk = newConnBlk
	br.lnStateBlk = lnStateBlk
	br.mu.Unlock()

	nwListenerSetNewConnHandler(ln, newConnBlk)
	nwListenerSetStateHandler(ln, lnStateBlk)
	nwListenerStart(ln)
	return true
}

func (br *p2pBridge) startBrowser() {
	params := nwParamsCreateSecureTCP(nwCfgDisableTLS, nwCfgDefaultTCP)
	if params == 0 {
		return
	}
	nwParamsSetIncludeP2P(params, true)
	desc := nwBrowseCreateBonjour(BonjourService, "local.")
	if desc == 0 {
		nwRelease(params)
		return
	}
	browser := nwBrowserCreate(desc, params)
	nwRelease(desc)
	nwRelease(params)
	if browser == 0 {
		return
	}
	nwBrowserSetQueue(browser, br.queue)

	resBlk := apple.NewBlock(func(_ objc.Block, oldRes, newRes uintptr, _ bool) {
		changes := nwBrowseResultGetChanges(oldRes, newRes)
		if changes&nwBrowseChangeResultRemoved != 0 && oldRes != 0 {
			if ep := nwBrowseResultCopyEndpoint(oldRes); ep != 0 {
				name := cStringPtr(nwEndpointGetBonjourName(ep))
				nwRelease(ep)
				if name != "" {
					br.forgetEndpoint(name)
				}
			}
			return
		}
		if newRes == 0 || changes&(nwBrowseChangeResultAdded|nwBrowseChangeInterfaceAdded) == 0 {
			return
		}
		ep := nwBrowseResultCopyEndpoint(newRes)
		if ep == 0 {
			return
		}
		name := cStringPtr(nwEndpointGetBonjourName(ep))
		if name == "" || name == br.selfName || !strings.HasPrefix(name, nwP2PServicePrefix) {
			nwRelease(ep)
			return
		}

		hasAWDL := false
		enumBlk := apple.NewBlock(func(_ objc.Block, iface uintptr) bool {
			if iface != 0 && isAppleDirectP2PInterfaceName(cStringPtr(nwInterfaceGetName(iface))) {
				hasAWDL = true
				return false
			}
			return true
		})
		nwBrowseResultEnumerateInterfaces(newRes, enumBlk)
		enumBlk.Release()

		br.rememberEndpoint(name, ep)
		// Dial immediately when direct AWDL/LLW radio is available OR when no LAN session exists yet (e.g. AP-isolated hotel/campus Wi-Fi).
		if hasAWDL || br.bus.PeerCount() == 0 {
			go br.dialEndpoint(name, ep, hasAWDL)
		} else {
			nwRelease(ep)
		}
	})

	var stBlk objc.Block
	stBlk = apple.NewBlock(func(_ objc.Block, state int32, _ uintptr) {
		// nw_browser_state_cancelled == 3, nw_browser_state_failed == 2
		if state == 3 {
			resBlk.Release()
			stBlk.Release()
			nwRelease(browser)
		} else if state == 2 {
			nwBrowserCancel(browser)
		}
	})

	br.mu.Lock()
	br.browser = browser
	br.browseResBlk = resBlk
	br.brStateBlk = stBlk
	br.mu.Unlock()

	nwBrowserSetResultsHandler(browser, resBlk)
	nwBrowserSetStateHandler(browser, stBlk)
	nwBrowserStart(browser)
}

func (br *p2pBridge) rememberEndpoint(name string, ep uintptr) {
	nwRetain(ep)
	br.mu.Lock()
	if br.closed {
		br.mu.Unlock()
		nwRelease(ep)
		return
	}
	if old, ok := br.knownPeers[name]; ok && old != 0 {
		nwRelease(old)
	}
	br.knownPeers[name] = ep
	br.mu.Unlock()
}

func (br *p2pBridge) forgetEndpoint(name string) {
	br.mu.Lock()
	old := br.knownPeers[name]
	delete(br.knownPeers, name)
	delete(br.dialingNames, name)
	br.mu.Unlock()
	if old != 0 {
		nwRelease(old)
	}
}

func (br *p2pBridge) RoamNow() {
	if br == nil {
		return
	}
	type target struct {
		name string
		ep   uintptr
	}
	var list []target
	br.mu.Lock()
	if !br.closed {
		for name, ep := range br.knownPeers {
			if ep != 0 {
				nwRetain(ep)
				list = append(list, target{name: name, ep: ep})
			}
		}
	}
	br.mu.Unlock()

	for _, t := range list {
		go br.dialEndpoint(t.name, t.ep, true)
	}
}

func (br *p2pBridge) Stop() {
	if br == nil {
		return
	}
	br.mu.Lock()
	if br.closed {
		br.mu.Unlock()
		return
	}
	br.closed = true
	ln := br.listener
	brw := br.browser
	br.listener = 0
	br.browser = 0
	peers := br.knownPeers
	br.knownPeers = map[string]uintptr{}
	br.mu.Unlock()

	for _, ep := range peers {
		if ep != 0 {
			nwRelease(ep)
		}
	}
	if brw != 0 {
		nwBrowserCancel(brw)
	}
	if ln != 0 {
		nwListenerCancel(ln)
	}
}

func (br *p2pBridge) dialEndpoint(serviceName string, retainedEP uintptr, preferAWDL bool) {
	defer nwRelease(retainedEP)

	br.mu.Lock()
	if br.closed {
		br.mu.Unlock()
		return
	}
	now := time.Now()
	if last, ok := br.dialingNames[serviceName]; ok && now.Sub(last) < 1500*time.Millisecond {
		br.mu.Unlock()
		return
	}
	br.dialingNames[serviceName] = now
	br.mu.Unlock()

	params := newP2PTCPParameters()
	if params == 0 {
		return
	}
	raw := nwConnectionCreate(retainedEP, params)
	nwRelease(params)
	if raw == 0 {
		return
	}

	nc, err := startAndAwaitNWConn(raw, br.queue, 3500*time.Millisecond)
	if err != nil {
		return
	}
	// If this outbound connection landed on ordinary infrastructure Wi-Fi (not awdl0/llw0) while Bus
	// already holds a healthy physical LAN or AWDL session, drop the redundant socket immediately.
	if !nc.isDirectP2P && preferAWDL && br.bus.hasHighTierSession() {
		_ = nc.Close()
		return
	}
	br.bus.admitExternalConn(nc, true, serviceName)
}

func (br *p2pBridge) acceptInboundNWConn(retainedConn uintptr) {
	br.mu.Lock()
	closed := br.closed
	br.mu.Unlock()
	if closed {
		nwRelease(retainedConn)
		return
	}
	nc, err := startAndAwaitNWConn(retainedConn, br.queue, 3500*time.Millisecond)
	if err != nil {
		return
	}
	br.bus.admitExternalConn(nc, false, "")
}

type nwAddr struct {
	addr string
}

func (a nwAddr) Network() string { return "tcp" }
func (a nwAddr) String() string  { return a.addr }

type nwRecvResult struct {
	data []byte
	eof  bool
	err  error
}

type nwConn struct {
	conn        uintptr
	isDirectP2P bool
	localAddr   nwAddr
	remoteAddr  nwAddr

	readyCh  chan error
	closedCh chan struct{}
	closeOne sync.Once

	stateBlk objc.Block
	sendBlk  objc.Block
	recvBlk  objc.Block

	sendDoneCh chan error
	recvDoneCh chan nwRecvResult

	readMu       sync.Mutex
	unread       []byte
	readEOF      bool
	recvInFlight bool

	writeMu sync.Mutex

	readDeadlineNano  atomic.Int64
	writeDeadlineNano atomic.Int64
}

func inspectNWConnInterface(conn uintptr) (ifName string, remoteIP string, directP2P bool) {
	path := nwConnectionCopyCurrentPath(conn)
	if path == 0 {
		return "", "", false
	}
	defer nwRelease(path)

	if nwPathCopyEffectiveRemoteEndpoint != nil && nwEndpointCopyAddressString != nil {
		if ep := nwPathCopyEffectiveRemoteEndpoint(path); ep != 0 {
			if rawPtr := nwEndpointCopyAddressString(ep); rawPtr != nil {
				s := strings.TrimSpace(cStringPtr(rawPtr))
				if nwFree != nil {
					nwFree(unsafe.Pointer(rawPtr))
				}
				if s != "" {
					clean := s
					if i := strings.IndexByte(clean, '%'); i >= 0 {
						clean = clean[:i]
					}
					if parsed := net.ParseIP(clean); parsed != nil && !parsed.IsUnspecified() {
						remoteIP = s
					}
				}
			}
			nwRelease(ep)
		}
	}

	enumBlk := apple.NewBlock(func(_ objc.Block, iface uintptr) bool {
		if iface == 0 {
			return true
		}
		name := cStringPtr(nwInterfaceGetName(iface))
		if name == "" {
			return true
		}
		if ifName == "" {
			ifName = name
		}
		if isAppleDirectP2PInterfaceName(name) {
			ifName = name
			directP2P = true
			return false
		}
		return true
	})
	nwPathEnumerateInterfaces(path, enumBlk)
	enumBlk.Release()
	return ifName, remoteIP, directP2P
}

// startAndAwaitNWConn consumes ownership of retainedConn, transitions it onto queue,
// and waits until nw_connection_state_ready (or timeout/failure).
func startAndAwaitNWConn(retainedConn, queue uintptr, timeout time.Duration) (*nwConn, error) {
	c := &nwConn{
		conn:       retainedConn,
		localAddr:  nwAddr{addr: "[fe80::1%awdl0]:53319"},
		remoteAddr: nwAddr{addr: "[fe80::2%en0]:53319"},
		readyCh:    make(chan error, 1),
		closedCh:   make(chan struct{}),
		sendDoneCh: make(chan error, 1),
		recvDoneCh: make(chan nwRecvResult, 1),
	}

	c.sendBlk = apple.NewBlock(func(_ objc.Block, errObj uintptr) {
		var err error
		if errObj != 0 {
			err = net.ErrClosed
		}
		select {
		case c.sendDoneCh <- err:
		default:
		}
	})

	c.recvBlk = apple.NewBlock(func(_ objc.Block, content, _ uintptr, isComplete bool, errObj uintptr) {
		var chunk []byte
		if content != 0 {
			var bufPtr *byte
			var sz uintptr
			mapped := nwDispatchDataMap(content, &bufPtr, &sz)
			if mapped != 0 {
				if bufPtr != nil && sz > 0 {
					chunk = make([]byte, int(sz))
					copy(chunk, unsafe.Slice(bufPtr, int(sz)))
				}
				nwDispatchRelease(mapped)
			}
		}
		var rerr error
		if errObj != 0 {
			rerr = net.ErrClosed
		}
		select {
		case c.recvDoneCh <- nwRecvResult{data: chunk, eof: isComplete, err: rerr}:
		default:
		}
	})

	var readyOnce sync.Once
	signalReady := func(err error) {
		readyOnce.Do(func() {
			c.readyCh <- err
		})
	}

	c.stateBlk = apple.NewBlock(func(_ objc.Block, state int32, _ uintptr) {
		switch state {
		case nwConnStateReady:
			ifName, remoteIP, isP2P := inspectNWConnInterface(c.conn)
			c.isDirectP2P = isP2P
			if ifName == "" {
				ifName = "en0"
			}
			c.localAddr = nwAddr{addr: "[fe80::1%" + ifName + "]:53319"}
			if remoteIP != "" {
				if isP2P && !strings.Contains(remoteIP, "%") && strings.Contains(remoteIP, ":") {
					remoteIP = remoteIP + "%" + ifName
				}
				c.remoteAddr = nwAddr{addr: net.JoinHostPort(remoteIP, "53319")}
			} else {
				seq := nwSyntheticSeq.Add(1) & 0xffff
				zone := ifName
				if !isP2P {
					// Preserve LAN Tier-3 priority when Network.framework resolved a Bonjour service
					// over infrastructure Wi-Fi without exposing a raw IP string, while marking it
					// synthetic (fe80::a170:*) so radar never attempts raw TCP dials to it.
					zone = "nwlan-" + ifName
				}
				c.remoteAddr = nwAddr{addr: "[" + formatSyntheticP2PIP(seq, zone) + "]:53319"}
			}
			signalReady(nil)
		case nwConnStateFailed:
			signalReady(errors.New("airpipe: nw_connection failed"))
			_ = c.Close()
		case nwConnStateCancelled:
			signalReady(net.ErrClosed)
			c.closeOne.Do(func() { close(c.closedCh) })
			// Terminal state guaranteed by Network.framework: safe to release retained blocks and connection object.
			c.sendBlk.Release()
			c.recvBlk.Release()
			stBlk := c.stateBlk
			c.stateBlk = 0
			nwRelease(c.conn)
			if stBlk != 0 {
				stBlk.Release()
			}
		}
	})

	nwConnectionSetQueue(retainedConn, queue)
	nwConnectionSetStateHandler(retainedConn, c.stateBlk)
	nwConnectionStart(retainedConn)

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-c.readyCh:
		if err != nil {
			_ = c.Close()
			return nil, err
		}
		return c, nil
	case <-timer.C:
		_ = c.Close()
		return nil, os.ErrDeadlineExceeded
	}
}

func deadlineTimer(nano int64) (*time.Timer, <-chan time.Time, bool) {
	if nano == 0 {
		return nil, nil, false
	}
	rem := time.Until(time.Unix(0, nano))
	if rem <= 0 {
		return nil, nil, true
	}
	t := time.NewTimer(rem)
	return t, t.C, false
}

func (c *nwConn) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	c.readMu.Lock()
	defer c.readMu.Unlock()

	if len(c.unread) > 0 {
		n := copy(b, c.unread)
		c.unread = c.unread[n:]
		if len(c.unread) == 0 {
			c.unread = nil
		}
		return n, nil
	}
	if c.readEOF {
		return 0, io.EOF
	}
	select {
	case <-c.closedCh:
		return 0, net.ErrClosed
	default:
	}

	timer, deadlineCh, expired := deadlineTimer(c.readDeadlineNano.Load())
	if expired {
		return 0, os.ErrDeadlineExceeded
	}
	if timer != nil {
		defer timer.Stop()
	}

	if !c.recvInFlight {
		c.recvInFlight = true
		reqMax := uint32(max(len(b), nwMaxReceiveBatch))
		nwConnectionReceive(c.conn, 1, reqMax, c.recvBlk)
	}

	select {
	case <-c.closedCh:
		return 0, net.ErrClosed
	case <-deadlineCh:
		// Leave recvInFlight = true so the next Read awaits the already-scheduled single receive callback.
		return 0, os.ErrDeadlineExceeded
	case res := <-c.recvDoneCh:
		c.recvInFlight = false
		if len(res.data) > 0 {
			n := copy(b, res.data)
			if n < len(res.data) {
				c.unread = res.data[n:]
			}
			if res.eof {
				c.readEOF = true
			}
			return n, nil
		}
		if res.eof {
			c.readEOF = true
			return 0, io.EOF
		}
		if res.err != nil {
			return 0, res.err
		}
		return 0, io.EOF
	}
}

func (c *nwConn) Write(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	select {
	case <-c.closedCh:
		return 0, net.ErrClosed
	default:
	}

	timer, deadlineCh, expired := deadlineTimer(c.writeDeadlineNano.Load())
	if expired {
		return 0, os.ErrDeadlineExceeded
	}
	if timer != nil {
		defer timer.Stop()
	}

	ddata := nwDispatchDataMake(unsafe.Pointer(&b[0]), uintptr(len(b)), 0, 0)
	if ddata == 0 {
		return 0, errors.New("airpipe: dispatch_data_create failed")
	}
	nwConnectionSend(c.conn, ddata, nwCtxDefaultStream, false, c.sendBlk)
	nwDispatchRelease(ddata)

	select {
	case <-c.closedCh:
		return 0, net.ErrClosed
	case <-deadlineCh:
		_ = c.Close()
		return 0, os.ErrDeadlineExceeded
	case err := <-c.sendDoneCh:
		if err != nil {
			return 0, err
		}
		return len(b), nil
	}
}

func (c *nwConn) Close() error {
	c.closeOne.Do(func() {
		close(c.closedCh)
		nwConnectionCancel(c.conn)
	})
	return nil
}

func (c *nwConn) LocalAddr() net.Addr  { return c.localAddr }
func (c *nwConn) RemoteAddr() net.Addr { return c.remoteAddr }

func (c *nwConn) SetDeadline(t time.Time) error {
	_ = c.SetReadDeadline(t)
	_ = c.SetWriteDeadline(t)
	return nil
}

func (c *nwConn) SetReadDeadline(t time.Time) error {
	if t.IsZero() {
		c.readDeadlineNano.Store(0)
	} else {
		c.readDeadlineNano.Store(t.UnixNano())
	}
	return nil
}

func (c *nwConn) SetWriteDeadline(t time.Time) error {
	if t.IsZero() {
		c.writeDeadlineNano.Store(0)
	} else {
		c.writeDeadlineNano.Store(t.UnixNano())
	}
	return nil
}
