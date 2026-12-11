package models

import (
	"fmt"
	"regexp"
	"strings"

	entityManagementModels "soli/formations/src/entityManagement/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ScenarioMachine is one machine of a lab: a machine template under a name.
// Order 0 is the main machine, the one every lab has and the one whose
// template is the lab's (Scenario.Template).
type ScenarioMachine struct {
	entityManagementModels.BaseModel
	ScenarioID uuid.UUID `gorm:"type:uuid;not null;index;index:idx_lab_machine_name,unique,where:deleted_at IS NULL;index:idx_lab_machine_order,unique,where:deleted_at IS NULL" json:"scenario_id" mapstructure:"scenario_id"`
	// Name is the machine's hostname and its terminal tab label: a DNS label,
	// unique in the lab.
	Name              string           `gorm:"type:varchar(63);not null;index:idx_lab_machine_name,unique,where:deleted_at IS NULL" json:"name" mapstructure:"name"`
	MachineTemplateID uuid.UUID        `gorm:"type:uuid;not null;index" json:"machine_template_id" mapstructure:"machine_template_id"`
	MachineTemplate   *MachineTemplate `gorm:"foreignKey:MachineTemplateID" json:"-"`
	// SetupScript is what the lab adds to this machine, run at each launch
	// after its template's script, or alone on a machine that started from
	// its template's build. Empty, nothing: the machine is its template's.
	SetupScript string `gorm:"type:text" json:"setup_script,omitempty" mapstructure:"setup_script"`
	// Order is the machine's place in the lab, unique in it; 0 is the main machine.
	Order int `gorm:"not null;default:0;index:idx_lab_machine_order,unique,where:deleted_at IS NULL" json:"order" mapstructure:"order"`
	// X and Y place the machine on the lab's network drawing.
	X float64 `gorm:"default:0" json:"x" mapstructure:"x"`
	Y float64 `gorm:"default:0" json:"y" mapstructure:"y"`
	// Color is the machine's on that drawing, one of LabMachineColors; "" is
	// the page's own choice, by the machine's order.
	Color string `gorm:"type:varchar(20);default:''" json:"color" mapstructure:"color"`
}

// LabMachineColors are the colours a machine may take on the drawing: keys the
// page gives a value to in each of its themes, never a value.
var LabMachineColors = []string{"purple", "blue", "orange", "green", "coral", "indigo"}

func (m ScenarioMachine) GetBaseModel() entityManagementModels.BaseModel {
	return m.BaseModel
}

func (m ScenarioMachine) GetReferenceObject() string {
	return "ScenarioMachine"
}

func (ScenarioMachine) TableName() string {
	return "scenario_machines"
}

// MainMachineOrder is the order of a lab's main machine.
const MainMachineOrder = 0

// DefaultMainMachineName names a main machine whose template has no hostname
// a machine name may take.
const DefaultMainMachineName = "main"

// labPartName is a lab machine's or switch's name: tt-backend's rule for both
// (backend/lab_runs.go validLabName, line 74: a lowercase letter, then up to
// 30 lowercase letters, digits or hyphens), without a trailing hyphen, as a
// machine's name is its hostname.
var labPartName = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,29}[a-z0-9])?$`)

// LabMachineNameProblem says what is wrong with a machine name, "" when
// nothing is (labPartName).
func LabMachineNameProblem(name string) string {
	return labPartNameProblem("machine", name)
}

// labPartNameProblem holds a lab machine's or switch's name to a lowercase
// DNS label: both are names on the lab's network.
func labPartNameProblem(part, name string) string {
	if labPartName.MatchString(name) {
		return ""
	}
	return fmt.Sprintf("%q is not a %s name: 1 to 31 lowercase letters, digits or hyphens, starting with a letter, not ending with a hyphen", name, part)
}

// MainMachineName is the name a main machine takes from its template's
// hostname, lowercased, or DefaultMainMachineName when that is no machine name.
func MainMachineName(hostname string) string {
	name := strings.ToLower(hostname)
	if LabMachineNameProblem(name) != "" {
		return DefaultMainMachineName
	}
	return name
}

// takeTemplateHostname names an unnamed machine after its template's hostname
// (MainMachineName), reading the template when only its id is set.
func (m *ScenarioMachine) takeTemplateHostname(tx *gorm.DB) error {
	if m.Name != "" {
		return nil
	}
	if m.MachineTemplate != nil {
		m.Name = MainMachineName(m.MachineTemplate.Hostname)
		return nil
	}
	var hostnames []string
	if err := tx.Session(&gorm.Session{NewDB: true}).Model(&MachineTemplate{}).
		Where("id = ?", m.MachineTemplateID).Pluck("hostname", &hostnames).Error; err != nil {
		return err
	}
	m.Name = DefaultMainMachineName
	if len(hostnames) > 0 {
		m.Name = MainMachineName(hostnames[0])
	}
	return nil
}

// MainMachine is the lab's main machine among its loaded machines, nil when
// they were not loaded or it has none.
func (s *Scenario) MainMachine() *ScenarioMachine {
	for i := range s.Machines {
		if s.Machines[i].Order == MainMachineOrder {
			return &s.Machines[i]
		}
	}
	return nil
}

// MainMachineTemplateID is the template of the lab's main machine, read from
// the database.
func MainMachineTemplateID(db *gorm.DB, scenarioID uuid.UUID) (uuid.UUID, error) {
	var ids []uuid.UUID
	if err := db.Session(&gorm.Session{NewDB: true}).Model(&ScenarioMachine{}).
		Where(map[string]any{"scenario_id": scenarioID, "order": MainMachineOrder}).
		Pluck("machine_template_id", &ids).Error; err != nil {
		return uuid.Nil, err
	}
	if len(ids) == 0 {
		return uuid.Nil, fmt.Errorf("scenario %s: %w", scenarioID, ErrMachineTemplateNotLoaded)
	}
	return ids[0], nil
}

// MainMachineOn is the machines of a new lab built on template: its main
// machine alone, named by Scenario.BeforeCreate.
func MainMachineOn(template *MachineTemplate) []ScenarioMachine {
	return []ScenarioMachine{{Order: MainMachineOrder, MachineTemplate: template}}
}

// MainTemplate is Template() for code behind that check: the main machine's
// template, nil when the machines were not loaded.
func (s *Scenario) MainTemplate() *MachineTemplate {
	template, _ := s.Template()
	return template
}

// LabMachineNames are the names a step of the lab may run on: its machines'
// and "", its main machine.
func LabMachineNames(db *gorm.DB, labID uuid.UUID) (map[string]bool, error) {
	var names []string
	if err := db.Model(&ScenarioMachine{}).Where("scenario_id = ?", labID).Pluck("name", &names).Error; err != nil {
		return nil, fmt.Errorf("load the lab's machines: %w", err)
	}
	known := map[string]bool{"": true}
	for _, name := range names {
		known[name] = true
	}
	return known, nil
}

// WithMainMachine preloads a lab's main machine alone, with its template and
// images: for the lists that read only that one (the catalogues).
func WithMainMachine(db *gorm.DB) *gorm.DB {
	return db.Preload("Machines", `"order" = ?`, MainMachineOrder).Preload("Machines.MachineTemplate.CompatibleInstanceTypes")
}
