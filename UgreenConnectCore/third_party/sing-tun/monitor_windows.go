package tun

import (
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/metacubex/sing-tun/internal/winipcfg"
	E "github.com/metacubex/sing/common/exceptions"
	"github.com/metacubex/sing/common/logger"
	"github.com/metacubex/sing/common/x/list"

	"golang.org/x/sys/windows"
)

// zeroTierFakeGatewayIp from
// https://github.com/zerotier/ZeroTierOne/blob/1.8.6/osdep/WindowsEthernetTap.cpp#L994
var zeroTierFakeGatewayIp = netip.MustParseAddr("25.255.255.254")

type networkUpdateMonitor struct {
	routeListener     *winipcfg.RouteChangeCallback
	interfaceListener *winipcfg.InterfaceChangeCallback
	errorHandler      E.Handler

	access    sync.Mutex
	callbacks list.List[NetworkUpdateCallback]
	logger    logger.Logger
}

func NewNetworkUpdateMonitor(logger logger.Logger) (NetworkUpdateMonitor, error) {
	return &networkUpdateMonitor{
		logger: logger,
	}, nil
}

func (m *networkUpdateMonitor) Start() error {
	routeListener, err := winipcfg.RegisterRouteChangeCallback(func(notificationType winipcfg.MibNotificationType, route *winipcfg.MibIPforwardRow2) {
		m.emit()
	})
	if err != nil {
		return err
	}
	m.routeListener = routeListener
	interfaceListener, err := winipcfg.RegisterInterfaceChangeCallback(func(notificationType winipcfg.MibNotificationType, iface *winipcfg.MibIPInterfaceRow) {
		m.emit()
	})
	if err != nil {
		routeListener.Unregister()
		return err
	}
	m.interfaceListener = interfaceListener
	return nil
}

func (m *networkUpdateMonitor) Close() error {
	if m.routeListener != nil {
		m.routeListener.Unregister()
		m.routeListener = nil
	}
	if m.interfaceListener != nil {
		m.interfaceListener.Unregister()
		m.interfaceListener = nil
	}
	return nil
}

func (m *defaultInterfaceMonitor) checkUpdate() error {
	rows, err := winipcfg.GetIPForwardTable2(windows.AF_INET)
	if err != nil {
		return err
	}

	lowestMetric := ^uint32(0)
	alias := ""
	var index int
	var selectedLUID winipcfg.LUID
	var gateway netip.Addr

	for _, row := range rows {
		if row.DestinationPrefix.PrefixLength != 0 {
			continue
		}

		if row.NextHop.Addr() == zeroTierFakeGatewayIp {
			continue
		}

		ifrow, err := row.InterfaceLUID.Interface()
		if err != nil || ifrow.OperStatus != winipcfg.IfOperStatusUp {
			continue
		}

		if ifrow.Type == winipcfg.IfTypePropVirtual || ifrow.Type == winipcfg.IfTypeSoftwareLoopback {
			continue
		}

		iface, err := row.InterfaceLUID.IPInterface(windows.AF_INET)
		if err != nil {
			continue
		}

		if !iface.Connected {
			continue
		}

		metric := row.Metric + iface.Metric
		if metric < lowestMetric {
			lowestMetric = metric
			alias = ifrow.Alias()
			index = int(ifrow.InterfaceIndex)
			selectedLUID = row.InterfaceLUID
			gateway = row.NextHop.Addr()
		}
	}

	if alias == "" {
		return ErrNoRoute
	}

	newInterface, err := m.interfaceFinder.ByIndex(index)
	if err != nil {
		return E.Cause(err, "find updated interface: ", alias)
	}
	dnsServers, _ := selectedLUID.DNS()
	physicalState := windowsPhysicalNetworkFingerprint(index, newInterface.Addresses, gateway, dnsServers)
	m.physicalNetworkAccess.Lock()
	previousPhysicalState := m.physicalNetworkState
	m.physicalNetworkState = physicalState
	m.physicalNetworkAccess.Unlock()
	physicalNetworkChanged := previousPhysicalState != "" && previousPhysicalState != physicalState
	if physicalNetworkChanged {
		m.logger.Info("physical network changed: old=", previousPhysicalState, " new=", physicalState)
	}
	oldInterface := m.defaultInterface.Swap(newInterface)
	if oldInterface != nil && oldInterface.Equals(*newInterface) && !physicalNetworkChanged {
		return nil
	}
	m.emit(newInterface, 0)
	return nil
}

func windowsPhysicalNetworkFingerprint(index int, addresses []netip.Prefix, gateway netip.Addr, dnsServers []netip.Addr) string {
	normalizedAddresses := append([]netip.Prefix(nil), addresses...)
	sort.Slice(normalizedAddresses, func(i, j int) bool {
		return normalizedAddresses[i].String() < normalizedAddresses[j].String()
	})
	normalizedDNS := append([]netip.Addr(nil), dnsServers...)
	sort.Slice(normalizedDNS, func(i, j int) bool {
		return normalizedDNS[i].String() < normalizedDNS[j].String()
	})
	addressParts := make([]string, 0, len(normalizedAddresses))
	for _, address := range normalizedAddresses {
		addressParts = append(addressParts, address.String())
	}
	dnsParts := make([]string, 0, len(normalizedDNS))
	for _, dnsServer := range normalizedDNS {
		dnsParts = append(dnsParts, dnsServer.String())
	}
	return fmt.Sprintf("if=%d;addr=%s;gateway=%s;dns=%s", index, strings.Join(addressParts, ","), gateway, strings.Join(dnsParts, ","))
}

func (m *defaultInterfaceMonitor) startPlatformNetworkPolling() {
	if m.platformPollStop != nil {
		return
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	m.platformPollStop = stop
	m.platformPollDone = done
	go func() {
		defer close(done)
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				m.postCheckUpdate()
			}
		}
	}()
}

func (m *defaultInterfaceMonitor) stopPlatformNetworkPolling() {
	if m.platformPollStop == nil {
		return
	}
	close(m.platformPollStop)
	<-m.platformPollDone
	m.platformPollStop = nil
	m.platformPollDone = nil
}
