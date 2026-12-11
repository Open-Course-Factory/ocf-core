package models

import (
	"fmt"
	"slices"
	"strings"

	entityManagementModels "soli/formations/src/entityManagement/models"

	"github.com/google/uuid"
)

// ScenarioSwitch is one switch of a lab's network. A lab switch joins the
// lab's machines only; never with a host address. The internet switch gives
// the machines plugged into it the way out.
type ScenarioSwitch struct {
	entityManagementModels.BaseModel
	ScenarioID uuid.UUID `gorm:"type:uuid;not null;index;index:idx_lab_switch_name,unique,where:deleted_at IS NULL" json:"scenario_id" mapstructure:"scenario_id"`
	// Name is unique in the lab.
	Name string `gorm:"type:varchar(63);not null;index:idx_lab_switch_name,unique,where:deleted_at IS NULL" json:"name" mapstructure:"name"`
	// Kind is one of the SwitchKind* values; a lab has one internet switch at most.
	Kind string  `gorm:"type:varchar(20);not null;default:'lab'" json:"kind" mapstructure:"kind"`
	X    float64 `gorm:"default:0" json:"x" mapstructure:"x"`
	Y    float64 `gorm:"default:0" json:"y" mapstructure:"y"`
}

// Switch kinds.
const (
	SwitchKindLab      = "lab"
	SwitchKindInternet = "internet"
)

func (s ScenarioSwitch) GetBaseModel() entityManagementModels.BaseModel { return s.BaseModel }
func (s ScenarioSwitch) GetReferenceObject() string                     { return "ScenarioSwitch" }
func (ScenarioSwitch) TableName() string                                { return "scenario_switches" }

// ShapeProblem says what is wrong with the switch on its own, and in which
// field; "" when nothing is.
func (s ScenarioSwitch) ShapeProblem() (field, problem string) {
	if problem := labPartNameProblem("switch", s.Name); problem != "" {
		return "name", problem
	}
	if s.Kind != SwitchKindLab && s.Kind != SwitchKindInternet {
		return "kind", fmt.Sprintf("switch kind %q is not one of %s, %s", s.Kind, SwitchKindLab, SwitchKindInternet)
	}
	return "", ""
}

// ScenarioCable plugs a port of a lab machine into a lab switch. Vlan makes
// it an access port of that VLAN, TaggedVlans a trunk carrying those; neither
// is an untagged port.
type ScenarioCable struct {
	entityManagementModels.BaseModel
	ScenarioID uuid.UUID `gorm:"type:uuid;not null;index" json:"scenario_id" mapstructure:"scenario_id"`
	MachineID  uuid.UUID `gorm:"type:uuid;not null;index;index:idx_lab_cable_port,unique,where:deleted_at IS NULL" json:"machine_id" mapstructure:"machine_id"`
	// Port is one of the machine's template's ports (DefaultPortName when it
	// declares none). A port takes one cable.
	Port     string    `gorm:"type:varchar(63);not null;index:idx_lab_cable_port,unique,where:deleted_at IS NULL" json:"port" mapstructure:"port"`
	SwitchID uuid.UUID `gorm:"type:uuid;not null;index" json:"switch_id" mapstructure:"switch_id"`
	// Vlan is 0 for no VLAN: a pointer could not be cleared by a PATCH.
	Vlan        int   `gorm:"default:0" json:"vlan" mapstructure:"vlan"`
	TaggedVlans []int `gorm:"type:text;serializer:json" json:"tagged_vlans" mapstructure:"tagged_vlans"`
	// MachineSide and SwitchSide are the side of the machine and of the switch
	// the cable is drawn on, one of CableSides; "" is the page's own choice.
	MachineSide string `gorm:"type:varchar(10);default:''" json:"machine_side" mapstructure:"machine_side"`
	SwitchSide  string `gorm:"type:varchar(10);default:''" json:"switch_side" mapstructure:"switch_side"`
}

func (c ScenarioCable) GetBaseModel() entityManagementModels.BaseModel { return c.BaseModel }
func (c ScenarioCable) GetReferenceObject() string                     { return "ScenarioCable" }
func (ScenarioCable) TableName() string                                { return "scenario_cables" }

// CableSides are the sides of a machine or switch a cable may be drawn on.
var CableSides = []string{"left", "right", "top", "bottom"}

// sideProblem says what is wrong with the side one end of a cable is drawn
// on, "" when nothing is.
func sideProblem(side string) string {
	if side == "" || slices.Contains(CableSides, side) {
		return ""
	}
	return fmt.Sprintf("side %q is not one of %s", side, strings.Join(CableSides, ", "))
}

// DefaultPortName is the one port of a machine whose template declares none.
const DefaultPortName = "eth0"

// VLAN ids a cable may carry.
const (
	MinVlan = 1
	MaxVlan = 4094
)

// VlanProblem says what is wrong with the cable's VLANs, "" when nothing is.
func (c ScenarioCable) VlanProblem() string {
	if c.Vlan != 0 && len(c.TaggedVlans) > 0 {
		return "a cable is an access port (vlan) or a trunk (tagged_vlans), not both"
	}
	if c.Vlan != 0 && !validVlan(c.Vlan) {
		return vlanRangeProblem(c.Vlan)
	}
	tagged := map[int]bool{}
	for _, vlan := range c.TaggedVlans {
		if !validVlan(vlan) {
			return vlanRangeProblem(vlan)
		}
		if tagged[vlan] {
			return fmt.Sprintf("VLAN %d is tagged twice", vlan)
		}
		tagged[vlan] = true
	}
	return ""
}

func validVlan(vlan int) bool { return vlan >= MinVlan && vlan <= MaxVlan }

func vlanRangeProblem(vlan int) string {
	return fmt.Sprintf("VLAN %d is not between %d and %d", vlan, MinVlan, MaxVlan)
}

// PortNames are the ports a cable may plug into on a machine of this template.
func (t MachineTemplate) PortNames() []string {
	if len(t.Ports) == 0 {
		return []string{DefaultPortName}
	}
	names := make([]string, 0, len(t.Ports))
	for _, port := range t.Ports {
		names = append(names, port.Name)
	}
	return names
}
