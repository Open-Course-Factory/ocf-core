package scenarios_test

// Pins MachineTemplate.ShapeProblems: what kind of machine it is, its network
// interfaces, container or VM, and its extra disks.

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"soli/formations/src/scenarios/models"
)

func validShape() models.MachineTemplate {
	return models.MachineTemplate{Name: "box", Kind: models.MachineKindServer, InstanceKind: models.InstanceKindContainer}
}

func TestMachineTemplateShapeProblems_ValidShapes_None(t *testing.T) {
	plain := validShape()
	router := validShape()
	router.Kind = models.MachineKindRouter
	router.InstanceKind = models.InstanceKindVM
	router.Ports = []models.MachinePort{{Name: "wan0", Role: "wan"}, {Name: "lan0", Role: "lan"}, {Name: "eth2"}}
	router.Disks = []models.MachineDisk{
		{Name: "raw", SizeGB: 64, Type: "block"},
		{Name: "data", SizeGB: 1, Type: "filesystem", Path: "/srv/data"},
	}
	for _, template := range []models.MachineTemplate{plain, router} {
		assert.Empty(t, template.ShapeProblems())
	}
}

func TestMachineTemplateShapeProblems_InvalidShapes_NameTheField(t *testing.T) {
	disk := func(d models.MachineDisk) []models.MachineDisk { return []models.MachineDisk{d} }
	cases := []struct {
		name  string
		edit  func(*models.MachineTemplate)
		field string
	}{
		{"no name", func(m *models.MachineTemplate) { m.Name = "  " }, "name"},
		{"name too long", func(m *models.MachineTemplate) { m.Name = strings.Repeat("n", 256) }, "name"},
		{"title too long", func(m *models.MachineTemplate) { m.Title = strings.Repeat("t", 501) }, "title"},
		{"hostname not a host label", func(m *models.MachineTemplate) { m.Hostname = "Web_01" }, "hostname"},
		{"os type too long", func(m *models.MachineTemplate) { m.OsType = strings.Repeat("o", 51) }, "os_type"},
		{"size too long", func(m *models.MachineTemplate) { m.InstanceType = strings.Repeat("s", 256) }, "instance_type"},
		{"unknown kind", func(m *models.MachineTemplate) { m.Kind = "toaster" }, "kind"},
		{"no kind", func(m *models.MachineTemplate) { m.Kind = "" }, "kind"},
		{"unknown instance kind", func(m *models.MachineTemplate) { m.InstanceKind = "virtual-machine" }, "instance_kind"},
		{"port without a name", func(m *models.MachineTemplate) { m.Ports = []models.MachinePort{{Role: "lan"}} }, "ports"},
		{"port name too long", func(m *models.MachineTemplate) { m.Ports = []models.MachinePort{{Name: "averyveryverylongname"}} }, "ports"},
		{"unknown port role", func(m *models.MachineTemplate) { m.Ports = []models.MachinePort{{Name: "eth0", Role: "dmz"}} }, "ports"},
		{"same port twice", func(m *models.MachineTemplate) { m.Ports = []models.MachinePort{{Name: "eth0"}, {Name: "eth0"}} }, "ports"},
		{"five disks", func(m *models.MachineTemplate) {
			m.Disks = []models.MachineDisk{{Name: "a", SizeGB: 1, Type: "filesystem", Path: "/a"}, {Name: "b", SizeGB: 1, Type: "filesystem", Path: "/b"},
				{Name: "c", SizeGB: 1, Type: "filesystem", Path: "/c"}, {Name: "d", SizeGB: 1, Type: "filesystem", Path: "/d"}, {Name: "e", SizeGB: 1, Type: "filesystem", Path: "/e"}}
		}, "disks"},
		{"disk without a name", func(m *models.MachineTemplate) {
			m.Disks = disk(models.MachineDisk{SizeGB: 1, Type: "filesystem", Path: "/a"})
		}, "disks"},
		{"disk name with a slash", func(m *models.MachineTemplate) {
			m.Disks = disk(models.MachineDisk{Name: "a/b", SizeGB: 1, Type: "filesystem", Path: "/a"})
		}, "disks"},
		{"empty disk", func(m *models.MachineTemplate) {
			m.Disks = disk(models.MachineDisk{Name: "a", SizeGB: 0, Type: "filesystem", Path: "/a"})
		}, "disks"},
		{"disk over 64 GB", func(m *models.MachineTemplate) {
			m.Disks = disk(models.MachineDisk{Name: "a", SizeGB: 65, Type: "filesystem", Path: "/a"})
		}, "disks"},
		{"unknown disk type", func(m *models.MachineTemplate) {
			m.Disks = disk(models.MachineDisk{Name: "a", SizeGB: 1, Type: "nfs", Path: "/a"})
		}, "disks"},
		{"filesystem without a path", func(m *models.MachineTemplate) {
			m.Disks = disk(models.MachineDisk{Name: "a", SizeGB: 1, Type: "filesystem"})
		}, "disks"},
		{"relative path", func(m *models.MachineTemplate) {
			m.Disks = disk(models.MachineDisk{Name: "a", SizeGB: 1, Type: "filesystem", Path: "srv"})
		}, "disks"},
		{"mounted over the root", func(m *models.MachineTemplate) {
			m.Disks = disk(models.MachineDisk{Name: "a", SizeGB: 1, Type: "filesystem", Path: "/"})
		}, "disks"},
		{"block disk on a container", func(m *models.MachineTemplate) {
			m.Disks = disk(models.MachineDisk{Name: "a", SizeGB: 1, Type: "block"})
		}, "disks"},
		{"same disk name twice", func(m *models.MachineTemplate) {
			m.Disks = []models.MachineDisk{{Name: "a", SizeGB: 1, Type: "filesystem", Path: "/a"}, {Name: "a", SizeGB: 1, Type: "filesystem", Path: "/b"}}
		}, "disks"},
		{"same path twice", func(m *models.MachineTemplate) {
			m.Disks = []models.MachineDisk{{Name: "a", SizeGB: 1, Type: "filesystem", Path: "/srv"}, {Name: "b", SizeGB: 1, Type: "filesystem", Path: "/srv/"}}
		}, "disks"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			template := validShape()
			tc.edit(&template)
			problems := template.ShapeProblems()
			if assert.Len(t, problems, 1) {
				assert.Equal(t, tc.field, problems[0].Field)
				assert.NotEmpty(t, problems[0].Problem)
			}
		})
	}
}
