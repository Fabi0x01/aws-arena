package ecs

import (
	"fmt"
	"strconv"
	"sync/atomic"
)

// ContainerDependency mirrors ECS container dependency declarations.
type ContainerDependency struct {
	ContainerName string `json:"containerName"`
	Condition     string `json:"condition"` // START, COMPLETE, SUCCESS, HEALTHY
}

// sortContainersByDependsOn performs a stable topological sort of container definitions
// so dependencies are started before dependents. Returns an error on dependency cycles.
func sortContainersByDependsOn(defs []ContainerDefinition) ([]ContainerDefinition, error) {
	if len(defs) <= 1 {
		return defs, nil
	}
	byName := make(map[string]int, len(defs))
	for i, d := range defs {
		byName[d.Name] = i
	}
	// 0 = unvisited, 1 = visiting, 2 = visited
	state := make([]int, len(defs))
	out := make([]ContainerDefinition, 0, len(defs))

	var visit func(idx int) error
	visit = func(idx int) error {
		if state[idx] == 2 {
			return nil
		}
		if state[idx] == 1 {
			return fmt.Errorf("circular container dependency involving %q", defs[idx].Name)
		}
		state[idx] = 1
		for _, dep := range defs[idx].DependsOn {
			depIdx, ok := byName[dep.ContainerName]
			if !ok {
				return fmt.Errorf("container %q depends on unknown container %q", defs[idx].Name, dep.ContainerName)
			}
			if err := visit(depIdx); err != nil {
				return err
			}
		}
		state[idx] = 2
		out = append(out, defs[idx])
		return nil
	}

	for i := range defs {
		if err := visit(i); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ecsCPUToDocker converts AWS ECS CPU units (e.g. 1024 = 1 vCPU) to Docker CPUs float64.
func ecsCPUToDocker(containerCPU int, taskCPU string) float64 {
	units := containerCPU
	if units <= 0 && taskCPU != "" {
		if v, err := strconv.Atoi(taskCPU); err == nil && v > 0 {
			units = v
		}
	}
	if units <= 0 {
		return 0
	}
	return float64(units) / 1024.0
}

var ecsSubnetRR uint64

func pickSubnetRoundRobin(subnets []string) string {
	if len(subnets) == 0 {
		return ""
	}
	if len(subnets) == 1 {
		return subnets[0]
	}
	idx := atomic.AddUint64(&ecsSubnetRR, 1) - 1
	return subnets[int(idx%uint64(len(subnets)))]
}

func isEssentialContainer(cd ContainerDefinition) bool {
	if cd.Essential == nil {
		return true
	}
	return *cd.Essential
}
