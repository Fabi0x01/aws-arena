package ecs

import "testing"

func TestB4DependsOnCPUAndRoundRobin(t *testing.T) {
	defs := []ContainerDefinition{
		{Name: "app", Image: "nginx", DependsOn: []ContainerDependency{{ContainerName: "init", Condition: "SUCCESS"}, {ContainerName: "sidecar", Condition: "START"}}},
		{Name: "sidecar", Image: "envoy"},
		{Name: "init", Image: "busybox"},
	}
	ordered, err := sortContainersByDependsOn(defs)
	if err != nil {
		t.Fatal(err)
	}
	if len(ordered) != 3 || ordered[2].Name != "app" {
		t.Fatalf("expected app last, got %+v", ordered)
	}

	// Cycle detection
	cyclic := []ContainerDefinition{
		{Name: "a", DependsOn: []ContainerDependency{{ContainerName: "b", Condition: "START"}}},
		{Name: "b", DependsOn: []ContainerDependency{{ContainerName: "a", Condition: "START"}}},
	}
	if _, err := sortContainersByDependsOn(cyclic); err == nil {
		t.Fatal("expected cycle error")
	}

	// CPU conversion
	if got := ecsCPUToDocker(1024, ""); got != 1.0 {
		t.Fatalf("expected 1.0 CPU, got %v", got)
	}
	if got := ecsCPUToDocker(0, "512"); got != 0.5 {
		t.Fatalf("expected 0.5 CPU, got %v", got)
	}

	// Multi-subnet round-robin
	subs := []string{"sub-a", "sub-b", "sub-c"}
	seen := map[string]bool{}
	for i := 0; i < 6; i++ {
		seen[pickSubnetRoundRobin(subs)] = true
	}
	if len(seen) != 3 {
		t.Fatalf("expected all 3 subnets selected, got %+v", seen)
	}
}
