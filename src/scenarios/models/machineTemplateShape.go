package models

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var machineKinds = []string{MachineKindServer, MachineKindClient, MachineKindRouter, MachineKindSwitch, MachineKindStorage, MachineKindFirewall}

var instanceKinds = []string{InstanceKindContainer, InstanceKindVM}

var portRoles = []string{"", "wan", "lan", "mgmt"}

// portNamePattern is a Linux interface name: at most 15 characters.
var portNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,15}$`)

// diskNamePattern fits the name into tt-backend's storage volume name.
var diskNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// Disk limits, the same as tt-backend's.
const (
	maxMachineDisks  = 4
	maxMachineDiskGB = 64
	diskTypeBlock    = "block"
	diskTypeFS       = "filesystem"
)

// DefaultKinds makes a template that names no kind a server, and one that
// names no instance kind a container.
func (t *MachineTemplate) DefaultKinds() {
	if t.Kind == "" {
		t.Kind = MachineKindServer
	}
	if t.InstanceKind == "" {
		t.InstanceKind = InstanceKindContainer
	}
}

// ShapeProblems checks what kind of machine the template is, its network
// interfaces, container or VM, and its extra disks. None when all are valid.
func (t MachineTemplate) ShapeProblems() []MachineFieldProblem {
	return collectMachineProblems([]MachineFieldProblem{
		{"name", nameProblem(t.Name)},
		{"name", tooLongProblem("name", t.Name, 255)},
		{"title", tooLongProblem("title", t.Title, 500)},
		{"hostname", hostnameProblem(t.Hostname)},
		{"os_type", tooLongProblem("os_type", t.OsType, 50)},
		{"instance_type", tooLongProblem("instance_type", t.InstanceType, 255)},
		{"kind", oneOfProblem("kind", t.Kind, machineKinds)},
		{"instance_kind", oneOfProblem("instance_kind", t.InstanceKind, instanceKinds)},
		{"ports", PortsProblem(t.Ports)},
		{"disks", disksProblem(t.Disks, t.InstanceKind)},
		{"compatible_instance_types", ImagesProblem(t.CompatibleInstanceTypes)},
	})
}

// nameProblem refuses a template without a name: the picker lists templates
// by it, and the startup backfill would otherwise take it for one of the
// templates step 1 made unnamed.
func nameProblem(name string) string {
	if strings.TrimSpace(name) == "" {
		return "name: a machine template needs a name"
	}
	return ""
}

// tooLongProblem refuses a value its column cannot hold, so that Postgres
// never fails an edit halfway.
func tooLongProblem(field, value string, max int) string {
	if utf8.RuneCountInString(value) > max {
		return fmt.Sprintf("%s: at most %d characters", field, max)
	}
	return ""
}

// hostnameProblem checks a hostname the template sets; none keeps the image's.
func hostnameProblem(hostname string) string {
	if hostname == "" {
		return ""
	}
	if err := ValidateScenarioHostname(hostname); err != nil {
		return err.Error()
	}
	return ""
}

// ImagesProblem refuses an image its columns cannot hold.
func ImagesProblem(images []ScenarioInstanceType) string {
	for _, image := range images {
		if problem := tooLongProblem("compatible_instance_types: instance_type", image.InstanceType, 255); problem != "" {
			return problem
		}
		if problem := tooLongProblem("compatible_instance_types: os_type", image.OsType, 50); problem != "" {
			return problem
		}
	}
	return ""
}

func oneOfProblem(field, value string, allowed []string) string {
	if slices.Contains(allowed, value) {
		return ""
	}
	return fmt.Sprintf("%s: %q is not one of %s", field, value, strings.Join(allowed, ", "))
}

// PortsProblem refuses ports a machine cannot have: names that are no
// interface name, a name given twice, an unknown role.
func PortsProblem(ports []MachinePort) string {
	seen := map[string]bool{}
	for _, port := range ports {
		if !portNamePattern.MatchString(port.Name) {
			return fmt.Sprintf("ports: %q is not an interface name (1 to 15 letters, digits, - or _)", port.Name)
		}
		if seen[port.Name] {
			return fmt.Sprintf("ports: %q is named twice", port.Name)
		}
		seen[port.Name] = true
		if !slices.Contains(portRoles, port.Role) {
			return fmt.Sprintf("ports: role %q of %q is not wan, lan, mgmt or empty", port.Role, port.Name)
		}
	}
	return ""
}

// disksProblem refuses a block disk on a container rather than switching the
// machine to a VM: the author chooses the instance kind, nobody else.
func disksProblem(disks []MachineDisk, instanceKind string) string {
	if len(disks) > maxMachineDisks {
		return fmt.Sprintf("disks: at most %d", maxMachineDisks)
	}
	names, paths := map[string]bool{}, map[string]bool{}
	for _, disk := range disks {
		if problem := diskProblem(disk, instanceKind); problem != "" {
			return problem
		}
		if names[disk.Name] {
			return fmt.Sprintf("disks: %q is named twice", disk.Name)
		}
		names[disk.Name] = true
		if disk.Type == diskTypeFS {
			mountPoint := path.Clean(disk.Path)
			if paths[mountPoint] {
				return fmt.Sprintf("disks: %q is mounted twice", mountPoint)
			}
			paths[mountPoint] = true
		}
	}
	return ""
}

func diskProblem(disk MachineDisk, instanceKind string) string {
	if !diskNamePattern.MatchString(disk.Name) {
		return fmt.Sprintf("disks: %q is not a disk name (lowercase letters, digits and -, up to 32)", disk.Name)
	}
	if disk.SizeGB < 1 || disk.SizeGB > maxMachineDiskGB {
		return fmt.Sprintf("disks: %q must be 1 to %d GB", disk.Name, maxMachineDiskGB)
	}
	switch disk.Type {
	case diskTypeFS:
		if !path.IsAbs(disk.Path) || path.Clean(disk.Path) == "/" {
			return fmt.Sprintf("disks: %q needs an absolute path, other than /, to mount it at", disk.Name)
		}
	case diskTypeBlock:
		if instanceKind != InstanceKindVM {
			return fmt.Sprintf("disks: %q is a block disk, which only a virtual machine (instance_kind vm) has", disk.Name)
		}
	default:
		return fmt.Sprintf("disks: type of %q is not block or filesystem", disk.Name)
	}
	return ""
}

// hostnamePattern is an RFC 1123 host label: lowercase letters, digits and
// hyphens, not starting or ending with a hyphen, at most 63 characters (the
// column size and the DNS limit).
var hostnamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ValidateScenarioHostname checks a scenario's terminal hostname.
func ValidateScenarioHostname(hostname string) error {
	if !hostnamePattern.MatchString(hostname) {
		return fmt.Errorf("hostname %q is invalid: use 1 to 63 lowercase letters, digits or hyphens, not starting or ending with a hyphen", hostname)
	}
	return nil
}
