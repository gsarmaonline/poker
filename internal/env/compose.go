package env

import "fmt"

type obj = map[string]any

// envCompose turns the output of `docker compose config --format json` into
// the config for one environment: shared services removed, host ports and
// fixed names dropped, everything on the environment's own network.
func envCompose(cfg obj, c *Config, project, network string, alias func(svc string) string) error {
	shared := c.SharedServices()
	services, _ := cfg["services"].(obj)
	for name := range c.Expose {
		if _, ok := services[name]; !ok || shared[name] {
			return fmt.Errorf("poker.yaml exposes %q, which is not a per-worktree service in the compose file", name)
		}
	}
	for name, v := range services {
		if shared[name] {
			delete(services, name)
			continue
		}
		s := v.(obj)
		delete(s, "container_name")
		delete(s, "ports")
		if deps, ok := s["depends_on"].(obj); ok {
			for d := range shared {
				delete(deps, d)
			}
		}
		if _, ok := s["network_mode"]; ok {
			return fmt.Errorf("service %q sets network_mode, which poker doesn't support yet", name)
		}
		var net any
		if _, ok := c.Expose[name]; ok {
			net = obj{"aliases": []string{alias(name)}}
		}
		s["networks"] = obj{"default": net}
	}
	cfg["name"] = project
	cfg["networks"] = obj{"default": obj{"name": network, "external": true}}
	unpinVolumes(cfg)
	return nil
}

// sharedCompose keeps only the shared services, as the user wrote them.
func sharedCompose(cfg obj, c *Config, project string) error {
	shared := c.SharedServices()
	services, _ := cfg["services"].(obj)
	for name := range shared {
		if _, ok := services[name]; !ok {
			return fmt.Errorf("poker.yaml refers to service %q, which is not in the compose file", name)
		}
	}
	for name, v := range services {
		if !shared[name] {
			delete(services, name)
			continue
		}
		s := v.(obj)
		delete(s, "container_name")
		if deps, ok := s["depends_on"].(obj); ok {
			for d := range deps {
				if !shared[d] {
					delete(deps, d)
				}
			}
		}
		s["networks"] = obj{"default": nil}
	}
	cfg["name"] = project
	delete(cfg, "networks")
	unpinVolumes(cfg)
	return nil
}

// unpinVolumes removes the resolved `name` from non-external volumes. Compose
// emits it as <original project>_<volume>; leaving it in would make every
// environment mount the same volume.
func unpinVolumes(cfg obj) {
	vols, _ := cfg["volumes"].(obj)
	for _, v := range vols {
		if m, ok := v.(obj); ok && m["external"] != true {
			delete(m, "name")
		}
	}
}
