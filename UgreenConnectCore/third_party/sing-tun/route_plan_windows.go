package tun

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/metacubex/sing-tun/internal/winipcfg"
	"github.com/metacubex/sing/common/control"
	E "github.com/metacubex/sing/common/exceptions"
	"github.com/metacubex/sing/common/x/list"

	"golang.org/x/sys/windows"
)

const (
	ugreenConnectTunDefaultMetric  = 0
	ugreenConnectTunSpecificMetric = 100
	ugreenConnectPhysicalMetric    = 0
)

type ugreenConnectRouteSpec struct {
	prefix  netip.Prefix
	target  ugreenConnectRouteTarget
	luid    winipcfg.LUID
	nextHop netip.Addr
	metric  uint32
}

func (s ugreenConnectRouteSpec) equal(other ugreenConnectRouteSpec) bool {
	return s.prefix == other.prefix && s.target == other.target && s.luid == other.luid && s.nextHop == other.nextHop && s.metric == other.metric
}

type ugreenConnectInstalledRoute struct {
	spec  ugreenConnectRouteSpec
	owned bool
}

type ugreenConnectPhysicalRoute struct {
	luid    winipcfg.LUID
	nextHop netip.Addr
}

type ugreenConnectWindowsRouteManager struct {
	mu                sync.Mutex
	statusMu          sync.RWMutex
	tunLUID           winipcfg.LUID
	options           Options
	plan              UgreenConnectRoutePlan
	installed         map[netip.Prefix]ugreenConnectInstalledRoute
	interfaceCallback *list.Element[DefaultInterfaceUpdateCallback]
	networkCallback   *list.Element[NetworkUpdateCallback]
	reconcileQueued   atomic.Bool
	closed            bool
	status            UgreenConnectRoutePlanStatus
}

func newUgreenConnectWindowsRouteManager(tunLUID winipcfg.LUID, options Options) *ugreenConnectWindowsRouteManager {
	return &ugreenConnectWindowsRouteManager{
		tunLUID:   tunLUID,
		options:   options,
		installed: make(map[netip.Prefix]ugreenConnectInstalledRoute),
	}
}

func (m *ugreenConnectWindowsRouteManager) start(plan UgreenConnectRoutePlan) error {
	if err := m.reconcile(plan); err != nil {
		return err
	}
	if m.options.InterfaceMonitor != nil {
		m.interfaceCallback = m.options.InterfaceMonitor.RegisterCallback(func(_ *control.Interface, _ int) {
			go func() {
				if err := m.reconcileCurrent(); err != nil && m.options.Logger != nil {
					m.options.Logger.Error(E.Cause(err, "reconcile UgreenConnect routes after interface update"))
				}
			}()
		})
	}
	if m.options.NetworkUpdateMonitor != nil {
		m.networkCallback = m.options.NetworkUpdateMonitor.RegisterCallback(func() {
			m.queueReconcile()
		})
	}
	return nil
}

func (m *ugreenConnectWindowsRouteManager) queueReconcile() {
	if !m.reconcileQueued.CompareAndSwap(false, true) {
		return
	}
	go func() {
		time.Sleep(250 * time.Millisecond)
		m.reconcileQueued.Store(false)
		if err := m.reconcileCurrent(); err != nil && m.options.Logger != nil {
			m.options.Logger.Error(E.Cause(err, "reconcile UgreenConnect routes after routing table update"))
		}
	}()
}

func (m *ugreenConnectWindowsRouteManager) reconcileCurrent() error {
	m.mu.Lock()
	plan := m.plan
	m.mu.Unlock()
	return m.reconcile(plan)
}

func (m *ugreenConnectWindowsRouteManager) reconcile(plan UgreenConnectRoutePlan) error {
	started := time.Now()
	m.setStatus(UgreenConnectRoutePlanStatus{State: "APPLYING", Version: plan.Version, UpdatedAt: started})
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		err := errors.New("UgreenConnect route manager is closed")
		m.setFailedStatus(plan.Version, started, err)
		return err
	}

	desiredTargets := buildUgreenConnectDesiredRoutes(plan, len(m.options.Inet4Address) > 0, len(m.options.Inet6Address) > 0)
	physical4, err4 := findUgreenConnectPhysicalRoute(windows.AF_INET, m.tunLUID)
	physical6, err6 := findUgreenConnectPhysicalRoute(windows.AF_INET6, m.tunLUID)
	stableInstallKey := ugreenConnectStableInstallKey(m.tunLUID, physical4, physical6, plan.StableGeoVersion)
	desired := make(map[netip.Prefix]ugreenConnectRouteSpec, len(desiredTargets))
	for prefix, target := range desiredTargets {
		spec := ugreenConnectRouteSpec{prefix: prefix, target: target}
		if target == ugreenConnectRouteTun {
			spec.luid = m.tunLUID
			if prefix.Addr().Is4() {
				spec.nextHop = m.options.Inet4GatewayAddr()
			} else {
				spec.nextHop = m.options.Inet6GatewayAddr()
			}
			if prefix.Bits() == 0 {
				spec.metric = ugreenConnectTunDefaultMetric
			} else {
				spec.metric = ugreenConnectTunSpecificMetric
			}
		} else {
			var physical ugreenConnectPhysicalRoute
			if prefix.Addr().Is4() {
				if err4 != nil {
					applyErr := E.Cause(err4, "find physical IPv4 route for ", prefix)
					m.setFailedStatus(plan.Version, started, applyErr)
					return applyErr
				}
				physical = physical4
			} else {
				if err6 != nil {
					applyErr := E.Cause(err6, "find physical IPv6 route for ", prefix)
					m.setFailedStatus(plan.Version, started, applyErr)
					return applyErr
				}
				physical = physical6
			}
			spec.luid = physical.luid
			spec.nextHop = physical.nextHop
			spec.metric = ugreenConnectPhysicalMetric
		}
		desired[prefix] = spec
	}

	var add []ugreenConnectRouteSpec
	var remove []ugreenConnectInstalledRoute
	unchanged := 0
	for prefix, spec := range desired {
		current, exists := m.installed[prefix]
		if exists && current.spec.equal(spec) {
			unchanged++
			continue
		}
		if exists {
			remove = append(remove, current)
		}
		add = append(add, spec)
	}
	for prefix, current := range m.installed {
		if _, exists := desired[prefix]; !exists {
			remove = append(remove, current)
		}
	}

	added := make([]ugreenConnectInstalledRoute, 0, len(add))
	for i, spec := range add {
		owned, addErr := addUgreenConnectRoute(spec)
		if addErr != nil {
			for j := len(added) - 1; j >= 0; j-- {
				if added[j].owned {
					_ = deleteUgreenConnectRoute(added[j].spec)
				}
			}
			applyErr := E.Cause(addErr, "add UgreenConnect route ", spec.prefix)
			m.setFailedStatus(plan.Version, started, applyErr)
			return applyErr
		}
		entry := ugreenConnectInstalledRoute{spec: spec, owned: owned}
		added = append(added, entry)
		if m.options.Logger != nil && (i+1)%500 == 0 {
			m.options.Logger.Info("UgreenConnect route plan applying version=", plan.Version, " added=", i+1, "/", len(add))
		}
	}
	removedOwned := make([]ugreenConnectInstalledRoute, 0, len(remove))
	for _, current := range remove {
		if current.owned {
			if err := deleteUgreenConnectRoute(current.spec); err != nil && !errors.Is(err, windows.ERROR_NOT_FOUND) {
				for _, removed := range removedOwned {
					_, _ = addUgreenConnectRoute(removed.spec)
				}
				for j := len(added) - 1; j >= 0; j-- {
					if added[j].owned {
						_ = deleteUgreenConnectRoute(added[j].spec)
					}
				}
				applyErr := E.Cause(err, "remove UgreenConnect route ", current.spec.prefix)
				m.setFailedStatus(plan.Version, started, applyErr)
				return applyErr
			}
			removedOwned = append(removedOwned, current)
		}
	}

	installed := make(map[netip.Prefix]ugreenConnectInstalledRoute, len(desired))
	for prefix, spec := range desired {
		if current, exists := m.installed[prefix]; exists && current.spec.equal(spec) {
			installed[prefix] = current
		}
	}
	for _, entry := range added {
		installed[entry.spec.prefix] = entry
	}
	m.installed = installed
	m.plan = plan
	m.setStatus(UgreenConnectRoutePlanStatus{
		State: "READY", Version: plan.Version, RouteCount: len(installed), Added: len(add), Removed: len(remove), Unchanged: unchanged,
		Elapsed: time.Since(started), UpdatedAt: time.Now(), StableInstallKey: stableInstallKey,
	})
	if m.options.Logger != nil {
		m.options.Logger.Info("UgreenConnect route plan ready version=", plan.Version, " add=", len(add), " remove=", len(remove), " unchanged=", unchanged, " elapsed=", time.Since(started))
	}
	return nil
}

func ugreenConnectStableInstallKey(tunLUID winipcfg.LUID, physical4, physical6 ugreenConnectPhysicalRoute, stableGeoVersion string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%d\x00%s\x00%d\x00%s\x00%s", tunLUID, physical4.luid, physical4.nextHop, physical6.luid, physical6.nextHop, stableGeoVersion)))
	return hex.EncodeToString(sum[:])
}

func (m *ugreenConnectWindowsRouteManager) setStatus(status UgreenConnectRoutePlanStatus) {
	m.statusMu.Lock()
	m.status = status
	m.statusMu.Unlock()
}

func (m *ugreenConnectWindowsRouteManager) setFailedStatus(version string, started time.Time, err error) {
	m.setStatus(UgreenConnectRoutePlanStatus{State: "FAILED", Version: version, Elapsed: time.Since(started), UpdatedAt: time.Now(), Error: err.Error()})
}

func (m *ugreenConnectWindowsRouteManager) getStatus() UgreenConnectRoutePlanStatus {
	m.statusMu.RLock()
	defer m.statusMu.RUnlock()
	return m.status
}

func (m *ugreenConnectWindowsRouteManager) close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.closed = true
	if m.interfaceCallback != nil && m.options.InterfaceMonitor != nil {
		m.options.InterfaceMonitor.UnregisterCallback(m.interfaceCallback)
		m.interfaceCallback = nil
	}
	if m.networkCallback != nil && m.options.NetworkUpdateMonitor != nil {
		m.options.NetworkUpdateMonitor.UnregisterCallback(m.networkCallback)
		m.networkCallback = nil
	}
	var lastErr error
	for _, current := range m.installed {
		if !current.owned || current.spec.target != ugreenConnectRoutePhysical {
			continue
		}
		if err := deleteUgreenConnectRoute(current.spec); err != nil && !errors.Is(err, windows.ERROR_NOT_FOUND) {
			lastErr = err
		}
	}
	m.installed = nil
	return lastErr
}

func addUgreenConnectRoute(spec ugreenConnectRouteSpec) (bool, error) {
	if _, err := spec.luid.Route(spec.prefix, spec.nextHop); err == nil {
		return false, nil
	} else if !errors.Is(err, windows.ERROR_NOT_FOUND) {
		return false, err
	}
	if err := spec.luid.AddRoute(spec.prefix, spec.nextHop, spec.metric); err != nil {
		if errors.Is(err, windows.ERROR_OBJECT_ALREADY_EXISTS) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func deleteUgreenConnectRoute(spec ugreenConnectRouteSpec) error {
	return spec.luid.DeleteRoute(spec.prefix, spec.nextHop)
}

func findUgreenConnectPhysicalRoute(family winipcfg.AddressFamily, tunLUID winipcfg.LUID) (ugreenConnectPhysicalRoute, error) {
	rows, err := winipcfg.GetIPForwardTable2(family)
	if err != nil {
		return ugreenConnectPhysicalRoute{}, err
	}
	bestMetric := ^uint32(0)
	var best ugreenConnectPhysicalRoute
	for _, row := range rows {
		if row.InterfaceLUID == tunLUID || row.DestinationPrefix.PrefixLength != 0 {
			continue
		}
		nextHop := row.NextHop.Addr()
		if !nextHop.IsValid() || nextHop.IsUnspecified() {
			continue
		}
		ifRow, err := row.InterfaceLUID.Interface()
		if err != nil || ifRow.OperStatus != winipcfg.IfOperStatusUp || ifRow.Type == winipcfg.IfTypePropVirtual || ifRow.Type == winipcfg.IfTypeSoftwareLoopback {
			continue
		}
		ipInterface, err := row.InterfaceLUID.IPInterface(family)
		if err != nil || !ipInterface.Connected {
			continue
		}
		metric := row.Metric + ipInterface.Metric
		if metric < bestMetric {
			bestMetric = metric
			best = ugreenConnectPhysicalRoute{luid: row.InterfaceLUID, nextHop: nextHop}
		}
	}
	if best.luid == 0 {
		return ugreenConnectPhysicalRoute{}, fmt.Errorf("no connected physical default route for family %d", family)
	}
	return best, nil
}
