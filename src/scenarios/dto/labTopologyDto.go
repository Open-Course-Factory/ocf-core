package dto

import (
	"time"

	"github.com/google/uuid"
)

// A lab's machines, switches and cables, edited on its network drawing. The
// hooks validate them (binding tags are inert on entity routes).

type CreateScenarioMachineInput struct {
	ScenarioID        uuid.UUID `json:"scenario_id" mapstructure:"scenario_id"`
	Name              string    `json:"name" mapstructure:"name"`
	MachineTemplateID uuid.UUID `json:"machine_template_id" mapstructure:"machine_template_id"`
	Order             int       `json:"order" mapstructure:"order"`
	SetupScript       string    `json:"setup_script" mapstructure:"setup_script"`
	X                 float64   `json:"x" mapstructure:"x"`
	Y                 float64   `json:"y" mapstructure:"y"`
	Color             string    `json:"color" mapstructure:"color"`
}

type EditScenarioMachineInput struct {
	Name              *string    `json:"name,omitempty" mapstructure:"name"`
	MachineTemplateID *uuid.UUID `json:"machine_template_id,omitempty" mapstructure:"machine_template_id"`
	Order             *int       `json:"order,omitempty" mapstructure:"order"`
	SetupScript       *string    `json:"setup_script,omitempty" mapstructure:"setup_script"`
	X                 *float64   `json:"x,omitempty" mapstructure:"x"`
	Y                 *float64   `json:"y,omitempty" mapstructure:"y"`
	Color             *string    `json:"color,omitempty" mapstructure:"color"`
}

type ScenarioMachineOutput struct {
	ID                uuid.UUID `json:"id"`
	ScenarioID        uuid.UUID `json:"scenario_id"`
	Name              string    `json:"name"`
	MachineTemplateID uuid.UUID `json:"machine_template_id"`
	Order             int       `json:"order"`
	// SetupScript is what the lab adds to the machine, after its template's
	// script; empty for a reader who may not run the lab.
	SetupScript string  `json:"setup_script"`
	X           float64 `json:"x"`
	Y           float64 `json:"y"`
	// Color is one of models.LabMachineColors; "" is the page's own choice.
	Color     string    `json:"color"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type CreateScenarioSwitchInput struct {
	ScenarioID uuid.UUID `json:"scenario_id" mapstructure:"scenario_id"`
	Name       string    `json:"name" mapstructure:"name"`
	Kind       string    `json:"kind" mapstructure:"kind"`
	X          float64   `json:"x" mapstructure:"x"`
	Y          float64   `json:"y" mapstructure:"y"`
}

type EditScenarioSwitchInput struct {
	Name *string  `json:"name,omitempty" mapstructure:"name"`
	Kind *string  `json:"kind,omitempty" mapstructure:"kind"`
	X    *float64 `json:"x,omitempty" mapstructure:"x"`
	Y    *float64 `json:"y,omitempty" mapstructure:"y"`
}

type ScenarioSwitchOutput struct {
	ID         uuid.UUID `json:"id"`
	ScenarioID uuid.UUID `json:"scenario_id"`
	Name       string    `json:"name"`
	Kind       string    `json:"kind"`
	X          float64   `json:"x"`
	Y          float64   `json:"y"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type CreateScenarioCableInput struct {
	ScenarioID  uuid.UUID `json:"scenario_id" mapstructure:"scenario_id"`
	MachineID   uuid.UUID `json:"machine_id" mapstructure:"machine_id"`
	Port        string    `json:"port" mapstructure:"port"`
	SwitchID    uuid.UUID `json:"switch_id" mapstructure:"switch_id"`
	Vlan        int       `json:"vlan" mapstructure:"vlan"`
	TaggedVlans []int     `json:"tagged_vlans" mapstructure:"tagged_vlans"`
	MachineSide string    `json:"machine_side" mapstructure:"machine_side"`
	SwitchSide  string    `json:"switch_side" mapstructure:"switch_side"`
}

type EditScenarioCableInput struct {
	MachineID   *uuid.UUID `json:"machine_id,omitempty" mapstructure:"machine_id"`
	Port        *string    `json:"port,omitempty" mapstructure:"port"`
	SwitchID    *uuid.UUID `json:"switch_id,omitempty" mapstructure:"switch_id"`
	Vlan        *int       `json:"vlan,omitempty" mapstructure:"vlan"`
	TaggedVlans *[]int     `json:"tagged_vlans,omitempty" mapstructure:"tagged_vlans"`
	MachineSide *string    `json:"machine_side,omitempty" mapstructure:"machine_side"`
	SwitchSide  *string    `json:"switch_side,omitempty" mapstructure:"switch_side"`
}

type ScenarioCableOutput struct {
	ID          uuid.UUID `json:"id"`
	ScenarioID  uuid.UUID `json:"scenario_id"`
	MachineID   uuid.UUID `json:"machine_id"`
	Port        string    `json:"port"`
	SwitchID    uuid.UUID `json:"switch_id"`
	Vlan        int       `json:"vlan"`
	TaggedVlans []int     `json:"tagged_vlans"`
	// MachineSide and SwitchSide are one of models.CableSides; "" is the
	// page's own choice.
	MachineSide string    `json:"machine_side"`
	SwitchSide  string    `json:"switch_side"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}
