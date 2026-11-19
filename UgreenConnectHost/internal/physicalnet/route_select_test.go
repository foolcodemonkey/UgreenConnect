package physicalnet

import "testing"

func TestSelectPhysicalRouteSkipsVirtualDefaultAndUsesLowestMetric(t *testing.T) {
	candidates := []routeCandidate{
		{interfaceIndex: 50, metric: 0, virtual: true},
		{interfaceIndex: 12, metric: 2},
		{interfaceIndex: 7, metric: 1},
	}

	got, err := selectPhysicalRoute(candidates)
	if err != nil {
		t.Fatalf("select physical route: %v", err)
	}
	if got.interfaceIndex != 7 {
		t.Fatalf("selected interface %d, want 7", got.interfaceIndex)
	}
}

func TestSelectPhysicalRouteRejectsVirtualOnlyRoutes(t *testing.T) {
	_, err := selectPhysicalRoute([]routeCandidate{{interfaceIndex: 50, virtual: true}})
	if err == nil {
		t.Fatal("virtual-only route set unexpectedly selected a physical interface")
	}
}
