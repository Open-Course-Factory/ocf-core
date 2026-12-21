package models

import (
	"cmp"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	entityManagementModels "soli/formations/src/entityManagement/models"
	terminalModels "soli/formations/src/terminalTrainer/models"

	"github.com/google/uuid"
	"github.com/mitchellh/mapstructure"
	"gorm.io/gorm"
)

// MachineTemplate is the machine a lab runs on: the image, its size and
// features, the setup script and what the learner's console looks like. A lab
// (Scenario) points at one. A lab created with a machine gets a template of
// its own (LabOwned); labs may also share one.
type MachineTemplate struct {
	entityManagementModels.BaseModel
	// Name, Title and Description are what the template picker shows, in the
	// one language the author wrote them in.
	Name        string `gorm:"type:varchar(255)" json:"name"`
	Title       string `gorm:"type:varchar(500)" json:"title"`
	Description string `gorm:"type:text" json:"description,omitempty"`
	// CategoryID files the template in the library under one of the
	// categories administrators keep. Labs never see it: changing it asks no
	// edit mode.
	CategoryID *uuid.UUID               `gorm:"type:uuid;index" json:"category_id,omitempty"`
	Category   *MachineTemplateCategory `gorm:"foreignKey:CategoryID;constraint:OnDelete:SET NULL" json:"-"`
	// OrganizationID is the organization whose teachers edit the template; nil
	// is a platform template only administrators edit.
	OrganizationID *uuid.UUID `gorm:"type:uuid;index" json:"organization_id,omitempty"`
	// CreatedByID is personal data: account erasure empties it
	// (anonymizeScenarioAuthorship).
	CreatedByID string `gorm:"type:varchar(255);index" json:"created_by_id"`
	// IsPublic offers the template to every organization's labs. Only a
	// platform administrator sets it.
	IsPublic bool `gorm:"default:false" json:"is_public"`
	// Kind is what the machine is in a lab's network drawing: one of the
	// MachineKind* values.
	Kind string `gorm:"type:varchar(20);default:'server'" json:"kind"`
	// Ports are the machine's network interfaces. None means one, eth0.
	Ports []MachinePort `gorm:"type:text;serializer:json" json:"ports"`
	// InstanceKind is container or virtual machine: one of the InstanceKind*
	// values, chosen by the author, never inferred.
	InstanceKind string `gorm:"type:varchar(20);default:'container'" json:"instance_kind"`
	// BrowserReady says the machine also runs in the learner's browser tab.
	BrowserReady bool `gorm:"default:false" json:"browser_ready"`
	// Disks are extra disks each run gets, empty, deleted with the run.
	Disks []MachineDisk `gorm:"type:text;serializer:json" json:"disks"`
	// LabOwned marks a template made for one lab, implicitly: when the lab was
	// created with its machine, imported, seeded or duplicated, or as the
	// frozen copy its labs keep. It is managed through its lab
	// (CanManageMachineTemplate) and never deleted with it: once no lab runs
	// on it, it is unused, for its managers to keep, promote or delete.
	LabOwned bool `gorm:"default:false" json:"lab_owned"`
	// Prebuild asks every backend to keep a build of the machine, its setup
	// script already run, that runs copy instead of building it each time.
	// A build keeps the disk as the script leaves it when it exits, not what
	// the script left running, and the script runs under the hostname
	// tpl-<hash>: state derived from $(hostname) belongs in a step. A
	// template whose runs cannot copy a build refuses it
	// (WhyRunsCannotCopyABuild).
	Prebuild bool `gorm:"default:false" json:"prebuild"`
	// RecipeHash names what a build bakes (ComputeRecipeHash): the disk as
	// the setup script leaves it, nothing it left running. The server keeps
	// it current on every write; no client sets it.
	RecipeHash string `gorm:"type:varchar(16);index" json:"-"`
	// FrozenAt is set on a copy kept for the labs that ran on a template
	// before its author changed it. A frozen template is never edited, only
	// copied.
	FrozenAt *time.Time `json:"frozen_at,omitempty"`

	InstanceType string `gorm:"type:varchar(255);not null" json:"instance_type"` // Incus image id
	Hostname     string `gorm:"type:varchar(63)" json:"hostname,omitempty"`
	// ShellPrompt is the PS1 the learner's login shell gets, written to
	// /etc/profile.d before the setup script runs. Empty leaves the image's
	// own prompt, which on a machine in the learner's browser is not Debian's.
	ShellPrompt      string `gorm:"type:text" json:"shell_prompt,omitempty" mapstructure:"shell_prompt"`
	OsType           string `gorm:"type:varchar(50)" json:"os_type,omitempty"` // deb, rpm, apk, pacman
	RequiredFeatures string `gorm:"type:text" json:"required_features,omitempty"`
	// BuildFeatures names session features attached only while the container is
	// provisioned, then removed. A scenario that installs packages needs the
	// network to build and never again; asking for it in RequiredFeatures buys a
	// whole session of egress and puts the scenario out of reach of every plan
	// that does not grant internet access.
	BuildFeatures string `gorm:"type:text" json:"build_features,omitempty" mapstructure:"build_features"`
	// SessionUser is the uid the learner's console runs as, when the scenario
	// needs one of its own. Nil means the distribution decides, which is root
	// for every image we ship.
	//
	// A scenario asks for this when its subject is the kernel refusing access:
	// root holds CAP_DAC_OVERRIDE, so it reads a mode-000 file and walks into a
	// mode-000 directory, and a mission about `chmod` is then a mission about
	// nothing. Pointer rather than int because 0 is a uid — a scenario that
	// says "root" and one that says nothing are different scenarios.
	SessionUser *int   `gorm:"" json:"session_user,omitempty" mapstructure:"session_user"`
	SetupScript string `gorm:"type:text" json:"setup_script,omitempty"`
	// MachineApps is the JSON array of the apps a run's machine in the
	// learner's browser offers to install, from LocalMachineApps, in the
	// launcher of unkernel's desktop (see MachineDisplay).
	MachineApps string `gorm:"type:text" json:"machine_apps,omitempty" mapstructure:"machine_apps"`
	// MachineLayers is the JSON array of the image layers, from
	// LocalMachineLayers, a run's machine in the learner's browser boots over
	// the network layer: k3s for a Kubernetes lab. The browser builds no layer
	// of such a template (a build is made over the network layer only); the
	// servers, which boot no layers, may prebuild it.
	MachineLayers string `gorm:"type:text" json:"machine_layers,omitempty" mapstructure:"machine_layers"`
	// MachineDisplay says what a run's machine in the learner's browser shows:
	// one of the ScenarioMachineDisplay* values. MachineApps matter only on a
	// desktop; a terminal scenario keeps them and ignores them.
	MachineDisplay string `gorm:"type:varchar(20);default:'terminal'" json:"machine_display,omitempty" mapstructure:"machine_display"`
	// MachineBoot is the JSON object of the LocalMachineBoot keys this
	// scenario sets over the platform's boot defaults; empty sets none.
	MachineBoot string `gorm:"type:text" json:"machine_boot,omitempty" mapstructure:"machine_boot"`

	CompatibleInstanceTypes []ScenarioInstanceType `gorm:"foreignKey:MachineTemplateID" json:"compatible_instance_types,omitempty"`
}

// Machine kinds, as a lab's network drawing shows them.
const (
	MachineKindServer   = "server"
	MachineKindClient   = "client"
	MachineKindRouter   = "router"
	MachineKindSwitch   = "switch"
	MachineKindStorage  = "storage"
	MachineKindFirewall = "firewall"
)

// Instance kinds, as tt-backend names them.
const (
	InstanceKindContainer = "container"
	InstanceKindVM        = "vm"
)

// MachineTemplateEditModeKey is the edit field that says what happens to the
// labs running on a template being edited: one of the MachineTemplateEditMode*
// values. It is not a column.
const MachineTemplateEditModeKey = "mode"

// MachineTemplateImagesKey is the edit field that replaces a template's
// images (its distributions). It is not a column.
const MachineTemplateImagesKey = "compatible_instance_types"

// What an edit of a template labs run on does to those labs.
const (
	// MachineTemplateEditModeFreeze keeps the current version, frozen, for the
	// labs running on it, and edits the template for the labs to come.
	MachineTemplateEditModeFreeze = "freeze"
	// MachineTemplateEditModeAll edits the template under every lab running on it.
	MachineTemplateEditModeAll = "all"
)

// MachinePort is one network interface of a machine. Role says which side of
// a router or firewall it faces: wan, lan, mgmt, or nothing.
type MachinePort struct {
	Name string `json:"name" mapstructure:"name"`
	Role string `json:"role,omitempty" mapstructure:"role"`
}

// MachineDisk is an extra disk of a machine: a raw block device (VM only) or
// a filesystem mounted at Path.
type MachineDisk struct {
	Name   string `json:"name" mapstructure:"name"`
	SizeGB int    `json:"size_gb" mapstructure:"size_gb"`
	Type   string `json:"type" mapstructure:"type"`
	Path   string `json:"path,omitempty" mapstructure:"path"`
}

func (t MachineTemplate) GetBaseModel() entityManagementModels.BaseModel {
	return t.BaseModel
}

func (t MachineTemplate) GetReferenceObject() string {
	return "MachineTemplate"
}

func (MachineTemplate) TableName() string {
	return "machine_templates"
}

// MachineCopy is a new template with t's machine, everything a run is built
// from, and none of its identity, publication, freeze or images: whoever
// copies says what those are.
func (t MachineTemplate) MachineCopy() *MachineTemplate {
	return &MachineTemplate{
		InstanceType:     t.InstanceType,
		Hostname:         t.Hostname,
		ShellPrompt:      t.ShellPrompt,
		OsType:           t.OsType,
		RequiredFeatures: t.RequiredFeatures,
		BuildFeatures:    t.BuildFeatures,
		SessionUser:      t.SessionUser,
		SetupScript:      t.SetupScript,
		MachineApps:      t.MachineApps,
		MachineLayers:    t.MachineLayers,
		MachineDisplay:   t.MachineDisplay,
		MachineBoot:      t.MachineBoot,
		Kind:             t.Kind,
		Ports:            slices.Clone(t.Ports),
		InstanceKind:     t.InstanceKind,
		BrowserReady:     t.BrowserReady,
		Disks:            slices.Clone(t.Disks),
		Prebuild:         t.Prebuild,
	}
}

// WithEdit is t with an edit's column updates applied: what the edit would
// save. Ports and disks may arrive JSON-encoded (the generic PATCH encodes
// serializer:json fields before the hooks run). The images and the mode are
// not columns and are left out.
func (t MachineTemplate) WithEdit(updates map[string]any) (MachineTemplate, error) {
	columns := maps.Clone(updates)
	delete(columns, MachineTemplateImagesKey)
	delete(columns, MachineTemplateEditModeKey)
	// mapstructure leaves a field alone on a nil value: a category taken off
	// is said here.
	if category, sent := columns["category_id"]; sent && category == nil {
		t.CategoryID = nil
		delete(columns, "category_id")
	}
	return ApplyEdit(t, columns)
}

// ApplyEdit is v with an edit's column updates applied, keyed by json name:
// what the edit would save. A list may arrive JSON-encoded (the generic PATCH
// encodes serializer:json fields before the hooks run).
func ApplyEdit[T any](v T, updates map[string]any) (T, error) {
	edited := v
	decoder, err := mapstructure.NewDecoder(&mapstructure.DecoderConfig{
		TagName: "json", Result: &edited, DecodeHook: jsonStringToSlice,
	})
	if err != nil {
		return v, err
	}
	return edited, decoder.Decode(updates)
}

// jsonStringToSlice decodes a JSON-encoded list into a slice field.
func jsonStringToSlice(from, to reflect.Type, data any) (any, error) {
	raw, isString := data.(string)
	if !isString || to.Kind() != reflect.Slice {
		return data, nil
	}
	decoded := reflect.New(to)
	if err := json.Unmarshal([]byte(raw), decoded.Interface()); err != nil {
		return nil, err
	}
	return decoded.Elem().Interface(), nil
}

// SameAs says other saves nothing new over t: same identity, publication and
// machine. No interfaces and no disks are the same, however written.
func (t MachineTemplate) SameAs(other MachineTemplate) bool {
	return t.Name == other.Name && t.Title == other.Title && t.Description == other.Description && sameCategory(t.CategoryID, other.CategoryID) &&
		t.IsPublic == other.IsPublic && reflect.DeepEqual(t.comparableMachine(), other.comparableMachine())
}

func sameCategory(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func (t MachineTemplate) comparableMachine() *MachineTemplate {
	machine := t.MachineCopy()
	if len(machine.Ports) == 0 {
		machine.Ports = nil
	}
	if len(machine.Disks) == 0 {
		machine.Disks = nil
	}
	return machine
}

// MachineTemplateColumns are the scenarios columns the machine template took
// over, under the same names. The old scenarios columns stay in the database,
// unread, as the rollback path.
var MachineTemplateColumns = []string{
	"instance_type", "os_type", "hostname", "shell_prompt", "session_user",
	"required_features", "build_features", "setup_script",
	"machine_apps", "machine_display", "machine_boot", "ports",
}

// TakeMachineTemplateUpdates moves the machine template's columns out of a
// scenario column update into a map of their own, and returns it.
func TakeMachineTemplateUpdates(updates map[string]any) map[string]any {
	machine := map[string]any{}
	for _, column := range MachineTemplateColumns {
		if value, ok := updates[column]; ok {
			machine[column] = value
			delete(updates, column)
		}
	}
	return machine
}

// UpdateScenarioTemplate writes machine column updates to the template of the
// scenario's main machine. An update with machine columns for a scenario
// without one fails: dropping it would leave the lab running the old machine.
func UpdateScenarioTemplate(tx *gorm.DB, scenario *Scenario, machine map[string]any) error {
	if len(machine) == 0 {
		return nil
	}
	templateID, err := MainMachineTemplateID(tx, scenario.ID)
	if err != nil {
		return err
	}
	// Through the struct, so serialized columns (ports) are encoded as on
	// any other save; Select writes exactly the named columns, zero values too.
	edited, err := ApplyEdit(MachineTemplate{}, machine)
	if err != nil {
		return err
	}
	if err := tx.Model(&MachineTemplate{}).Where("id = ?", templateID).Select(slices.Collect(maps.Keys(machine))).Updates(&edited).Error; err != nil {
		return err
	}
	return RefreshRecipeHash(tx, templateID)
}

// MachinesRunningOn are the live machines of live labs, of any order, that
// run on the template. A deleted lab runs on nothing: labs are never
// restored. The one query behind every "who runs on it": deleting it, editing
// it, freezing it, retiring it.
func MachinesRunningOn(db *gorm.DB, templateID uuid.UUID) *gorm.DB {
	return MachinesRunningOnAny(db, []uuid.UUID{templateID})
}

// MachinesRunningOnAny is MachinesRunningOn for several templates at once.
func MachinesRunningOnAny(db *gorm.DB, templateIDs []uuid.UUID) *gorm.DB {
	liveLabs := db.Session(&gorm.Session{NewDB: true}).Model(&Scenario{}).Select("id")
	return db.Model(&ScenarioMachine{}).
		Where("scenario_machines.machine_template_id IN ? AND scenario_machines.scenario_id IN (?)", templateIDs, liveLabs)
}

// LabCountsOn counts, for each template, the live labs with a machine
// running on it (MachinesRunningOnAny): LabsRunningOn's count for a page of
// templates in one query. A template no lab runs on is absent.
func LabCountsOn(db *gorm.DB, templateIDs []uuid.UUID) (map[uuid.UUID]int, error) {
	counts := map[uuid.UUID]int{}
	if len(templateIDs) == 0 {
		return counts, nil
	}
	var rows []struct {
		MachineTemplateID uuid.UUID
		Labs              int
	}
	err := MachinesRunningOnAny(db, templateIDs).
		Select("scenario_machines.machine_template_id, COUNT(DISTINCT scenario_machines.scenario_id) AS labs").
		Group("scenario_machines.machine_template_id").Scan(&rows).Error
	for _, row := range rows {
		counts[row.MachineTemplateID] = row.Labs
	}
	return counts, err
}

// LabsRunningOn are the live labs with a machine running on the template
// (MachinesRunningOn).
func LabsRunningOn(db *gorm.DB, templateID uuid.UUID) *gorm.DB {
	machines := MachinesRunningOn(db.Session(&gorm.Session{NewDB: true}), templateID).Select("scenario_machines.scenario_id")
	return db.Model(&Scenario{}).Where("scenarios.id IN (?)", machines)
}

// TemplatesInUse are the ids of the templates live labs run on: the set form
// of LabsRunningOn, kept beside it so the two say the same. An archived lab
// still uses its template; a deleted one uses none.
func TemplatesInUse(db *gorm.DB) *gorm.DB {
	liveLabs := db.Session(&gorm.Session{NewDB: true}).Model(&Scenario{}).Select("id")
	return db.Model(&ScenarioMachine{}).Select("scenario_machines.machine_template_id").
		Where("scenario_machines.scenario_id IN (?)", liveLabs)
}

// TemplatesOfLab are the ids of the templates lab's live machines run on.
func TemplatesOfLab(db *gorm.DB, labID uuid.UUID) *gorm.DB {
	return db.Model(&ScenarioMachine{}).Select("scenario_machines.machine_template_id").
		Where("scenario_machines.scenario_id = ?", labID)
}

// TemplatesUsableIn are the templates a machine of the organization orgID
// (nil: of the platform) may be built from: public ones and that
// organization's, never a frozen copy (a frozen version is only reached by
// freezing). Labs and template sessions both start from it.
func TemplatesUsableIn(db *gorm.DB, orgID *uuid.UUID) *gorm.DB {
	templates := db.Model(&MachineTemplate{}).Where("machine_templates.frozen_at IS NULL")
	if orgID == nil {
		return templates.Where("machine_templates.is_public = ? OR machine_templates.organization_id IS NULL", true)
	}
	return templates.Where("machine_templates.is_public = ? OR machine_templates.organization_id = ?", true, *orgID)
}

// TemplatesALabMayRunOn are the templates lab may run on, the one rule the
// lab's template pick checks (RequireTemplateTheLabMayRunOn) and the editor
// lists: those usable in its organization (TemplatesUsableIn), and a lab's
// own template only for its own lab; any other lab picks it once it is in
// the library. TemplatesUsableIn's organization clause is the SQL form of
// MachineTemplate.UsableIn: keep the two in step.
func TemplatesALabMayRunOn(db *gorm.DB, lab *Scenario) *gorm.DB {
	return TemplatesUsableIn(db, lab.OrganizationID).Where("machine_templates.lab_owned = ? OR machine_templates.id IN (?)", false,
		TemplatesOfLab(db.Session(&gorm.Session{NewDB: true}), lab.ID))
}

// LastRunOn is when a machine last started on the template, the runs of
// deleted labs included; nil when none did. A run machine records the
// template it started on (Terminal.MachineTemplateID), and that template is
// the one credited. Runs from before that record fall back to their lab's
// machines: a machine removed from its lab credits only the runs started
// before it went; one added later is credited with the lab's earlier runs
// too, as migrated machines carry no older date.
func LastRunOn(db *gorm.DB, templateID uuid.UUID) (*time.Time, error) {
	lastRuns, err := LastRunsOn(db, []uuid.UUID{templateID})
	return lastRuns[templateID], err
}

// LastRunsOn is LastRunOn for a page of templates, in two grouped queries. A
// template that never ran is absent.
func LastRunsOn(db *gorm.DB, templateIDs []uuid.UUID) (map[uuid.UUID]*time.Time, error) {
	lastRuns := map[uuid.UUID]*time.Time{}
	if len(templateIDs) == 0 {
		return lastRuns, nil
	}
	recorded, err := lastRecordedStartsOn(db, templateIDs)
	if err != nil {
		return nil, err
	}
	unrecorded, err := lastUnrecordedRunsOn(db, templateIDs)
	if err != nil {
		return nil, err
	}
	for _, starts := range [][]templateStart{recorded, unrecorded} {
		for _, start := range starts {
			startedAt := start.StartedAt.Time
			if latest := lastRuns[start.MachineTemplateID]; latest == nil || startedAt.After(*latest) {
				lastRuns[start.MachineTemplateID] = &startedAt
			}
		}
	}
	return lastRuns, nil
}

// templateStart is when a machine last started on a template.
type templateStart struct {
	MachineTemplateID uuid.UUID
	StartedAt         aggregateTime
}

// aggregateTime scans a MAX() of a time column. SQLite answers an aggregate
// as the text it stores, without the column's type; PostgreSQL as a time.
type aggregateTime struct{ time.Time }

// sqliteTimeLayout is how the SQLite driver stores a time.
const sqliteTimeLayout = "2006-01-02 15:04:05.999999999-07:00"

func (t *aggregateTime) Scan(value any) error {
	switch v := value.(type) {
	case time.Time:
		t.Time = v
		return nil
	case string:
		parsed, err := time.Parse(sqliteTimeLayout, v)
		t.Time = parsed
		return err
	}
	return fmt.Errorf("aggregate time: unexpected %T", value)
}

// Value lets GORM take aggregateTime for a column type; it is only scanned.
func (t aggregateTime) Value() (driver.Value, error) { return t.Time, nil }

// lastRecordedStartsOn is, for each template, when the latest machine that
// recorded starting on it was created.
func lastRecordedStartsOn(db *gorm.DB, templateIDs []uuid.UUID) ([]templateStart, error) {
	var starts []templateStart
	err := db.Unscoped().Model(&terminalModels.Terminal{}).
		Select("machine_template_id, MAX(created_at) AS started_at").
		Where("machine_template_id IN ?", templateIDs).
		Group("machine_template_id").Scan(&starts).Error
	return starts, err
}

// lastUnrecordedRunsOn is, for each template, when the latest run that
// recorded no template, of a lab with a machine on it, started.
func lastUnrecordedRunsOn(db *gorm.DB, templateIDs []uuid.UUID) ([]templateStart, error) {
	var starts []templateStart
	err := db.Model(&ScenarioSession{}).Joins("JOIN scenario_machines ON scenario_machines.scenario_id = scenario_sessions.scenario_id").
		Select("scenario_machines.machine_template_id, MAX(scenario_sessions.started_at) AS started_at").
		Where("scenario_machines.machine_template_id IN ?", templateIDs).
		Where("scenario_machines.deleted_at IS NULL OR scenario_sessions.started_at < scenario_machines.deleted_at").
		Where("NOT EXISTS (SELECT 1 FROM terminals WHERE terminals.session_id = scenario_sessions.terminal_session_id AND terminals.machine_template_id IS NOT NULL)").
		Group("scenario_machines.machine_template_id").Scan(&starts).Error
	return starts, err
}

// TemplateSharedBeyond says whether the template is more than lab's own: in
// the library (not LabOwned), public, frozen, or run by another live lab
// (LabsRunningOn). Such a template is never written through one lab: the lab
// PATCH refuses, a re-import copies it.
func TemplateSharedBeyond(db *gorm.DB, templateID, labID uuid.UUID) (bool, error) {
	var template MachineTemplate
	if err := db.Select("id", "is_public", "frozen_at", "lab_owned").First(&template, "id = ?", templateID).Error; err != nil {
		return false, err
	}
	if !template.LabOwned || template.IsPublic || template.FrozenAt != nil {
		return true, nil
	}
	var otherLabs int64
	err := LabsRunningOn(db, templateID).Where("scenarios.id <> ?", labID).Count(&otherLabs).Error
	return otherLabs > 0, err
}

// RewriteLabMachine writes a re-import's machine columns and images to lab:
// on its own template in place, or, when that template is shared
// (TemplateSharedBeyond), on a new template of the lab's own, the shared one
// untouched.
func RewriteLabMachine(tx *gorm.DB, lab *Scenario, machine map[string]any, images []ScenarioInstanceType) error {
	var main ScenarioMachine
	if err := tx.Where(map[string]any{"scenario_id": lab.ID, "order": MainMachineOrder}).First(&main).Error; err != nil {
		return fmt.Errorf("scenario %s: %w", lab.ID, ErrMachineTemplateNotLoaded)
	}
	templateID := main.MachineTemplateID
	shared, err := TemplateSharedBeyond(tx, templateID, lab.ID)
	if err != nil {
		return err
	}
	if shared {
		if templateID, err = GiveMachineItsOwnTemplate(tx, lab, main); err != nil {
			return err
		}
	}
	if err := UpdateScenarioTemplate(tx, lab, machine); err != nil {
		return err
	}
	return ReplaceTemplateImages(tx, templateID, lab.ID, images)
}

// UsableIn says a lab of the organization orgID (nil: a platform lab) may run
// on the template: a public one, or one of that same organization.
// Its SQL form is TemplatesUsableIn.
func (t MachineTemplate) UsableIn(orgID *uuid.UUID) bool {
	if t.IsPublic {
		return true
	}
	if t.OrganizationID == nil || orgID == nil {
		return t.OrganizationID == nil && orgID == nil
	}
	return *t.OrganizationID == *orgID
}

// GiveMachineItsOwnTemplate moves the lab's machine to a new template of the
// lab's own, in lab's organization, a copy, images included, of the one it
// runs on now, and returns the copy's id. The main machine's is named after
// the lab, another's after the lab and the machine.
func GiveMachineItsOwnTemplate(tx *gorm.DB, lab *Scenario, machine ScenarioMachine) (uuid.UUID, error) {
	var current MachineTemplate
	if err := tx.First(&current, "id = ?", machine.MachineTemplateID).Error; err != nil {
		return uuid.Nil, err
	}
	images, err := ImagesForACopy(tx, current.ID)
	if err != nil {
		return uuid.Nil, err
	}
	own := current.MachineCopy()
	own.CompatibleInstanceTypes = images
	own.markImagesAddedBy(lab.ID)
	if machine.Order == MainMachineOrder {
		own.LabOwned = true
		own.takeLabIdentity(lab)
	} else {
		own.TakeLabMachineIdentity(lab, machine.Name)
	}
	if err := tx.Create(own).Error; err != nil {
		return uuid.Nil, err
	}
	err = tx.Model(&ScenarioMachine{}).Where("id = ?", machine.ID).Update("machine_template_id", own.ID).Error
	return own.ID, err
}

// GetRequiredFeatures parses the RequiredFeatures JSON array field
func (t MachineTemplate) GetRequiredFeatures() ([]string, error) {
	return parseJSONNames(t.RequiredFeatures, "required_features")
}

// GetFeaturesMap returns required features as a map[string]bool for composed sessions
func (t MachineTemplate) GetFeaturesMap() (map[string]bool, error) {
	return featureNamesToMap(t.GetRequiredFeatures())
}

// GetBuildFeatures parses the BuildFeatures JSON array field
func (t MachineTemplate) GetBuildFeatures() ([]string, error) {
	return parseJSONNames(t.BuildFeatures, "build_features")
}

// GetBuildFeaturesMap returns build-only features as a map[string]bool for
// composed sessions. These are attached to provision the container and taken
// away once it is built — see the build_features field.
func (t MachineTemplate) GetBuildFeaturesMap() (map[string]bool, error) {
	return featureNamesToMap(t.GetBuildFeatures())
}

// GetMachineApps parses the MachineApps JSON array. None means none.
func (t MachineTemplate) GetMachineApps() ([]string, error) {
	return parseJSONNames(t.MachineApps, "machine_apps")
}

// OffersMachineApps reports whether the template offers apps to install
// from the launcher. An unreadable list offers none.
func (t MachineTemplate) OffersMachineApps() bool {
	apps, err := t.GetMachineApps()
	return err == nil && len(apps) > 0
}

// PrefersDesktop says the machine shows a desktop wherever its run can
// (MachineSwitches.ShownDesktops), and a terminal elsewhere.
func (t *MachineTemplate) PrefersDesktop() bool {
	return t.MachineDisplay == ScenarioMachineDisplayDesktop
}

// MachineProblems checks the template's machine fields: machine_apps,
// machine_display, machine_boot and shell_prompt. None when all are valid.
func (t MachineTemplate) MachineProblems() []SettingProblem {
	return collectSettingProblems([]SettingProblem{
		{"machine_apps", ScenarioMachineAppsProblem(t.MachineApps)},
		{"machine_layers", MachineLayersProblem(t.MachineLayers)},
		{"machine_display", ScenarioMachineDisplayProblem(t.MachineDisplay)},
		{"machine_boot", ScenarioMachineBootProblem(t.MachineBoot)},
		{"shell_prompt", ScenarioShellPromptProblem(t.ShellPrompt)},
	})
}

// shellPromptEndings are the endings tt-backend's command recorder cuts a
// console line after (stripPrompt in tt-backend's command_extractor.go): keep
// both lists the same.
var shellPromptEndings = []string{"$ ", "# ", "> ", "% "}

// ScenarioShellPromptProblem says what is wrong with a shell prompt, "" when
// nothing is. Without one of the endings the recorder cuts, the prompt would
// be recorded as part of every command the learner types.
func ScenarioShellPromptProblem(prompt string) string {
	if prompt == "" || slices.ContainsFunc(shellPromptEndings, func(ending string) bool { return strings.HasSuffix(prompt, ending) }) {
		return ""
	}
	return `shell_prompt: end it with "$ ", "# ", "> " or "% ", which command recording needs to tell the prompt from the command`
}

func collectSettingProblems(checks []SettingProblem) []SettingProblem {
	var problems []SettingProblem
	for _, check := range checks {
		if check.Problem != "" {
			problems = append(problems, check)
		}
	}
	return problems
}

func parseJSONNames(raw, field string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	var names []string
	if err := json.Unmarshal([]byte(raw), &names); err != nil {
		return nil, fmt.Errorf("invalid %s format (must be JSON array): %w", field, err)
	}
	return names, nil
}

// LocalMachineLayers are the image layers a template may have its machine in
// the learner's browser boot over the network layer (MachineLayers).
var LocalMachineLayers = []string{"k3s"}

// GetMachineLayers parses the MachineLayers JSON array. None means none.
func (t MachineTemplate) GetMachineLayers() ([]string, error) {
	return parseJSONNames(t.MachineLayers, "machine_layers")
}

// HasMachineLayers is whether the template boots layers of its own in the
// browser. Unparseable reads as none: the hooks refuse it on save.
func (t MachineTemplate) HasMachineLayers() bool {
	layers, _ := t.GetMachineLayers()
	return len(layers) > 0
}

// MachineLayersProblem says what is wrong with a template's machine_layers,
// "" when nothing is: a layer of no list.
func MachineLayersProblem(machineLayers string) string {
	layers, err := MachineTemplate{MachineLayers: machineLayers}.GetMachineLayers()
	if err != nil {
		return err.Error()
	}
	for _, layer := range layers {
		if !slices.Contains(LocalMachineLayers, layer) {
			return fmt.Sprintf("machine_layers: %q is not one of %s", layer, strings.Join(LocalMachineLayers, ", "))
		}
	}
	return ""
}

// ScenarioMachineAppsProblem says what is wrong with a scenario's
// machine_apps value, "" when nothing is.
func ScenarioMachineAppsProblem(machineApps string) string {
	apps, err := MachineTemplate{MachineApps: machineApps}.GetMachineApps()
	if err != nil {
		return err.Error()
	}
	for _, app := range apps {
		if !slices.Contains(LocalMachineApps, app) {
			return fmt.Sprintf("machine_apps: %q is not an app a scenario may offer", app)
		}
	}
	return ""
}

// AcceptsOsType is whether the template runs on a distribution of package
// family osType: any, when it names none.
func (t *MachineTemplate) AcceptsOsType(osType string) bool {
	return t.OsType == "" || t.OsType == osType
}

// BrowserRefusal is why the learner's browser cannot run the template's
// machine alone, one of the LocalLabRun* keys (LabNetwork.RefusedBy); "" when
// it can. The template's images must be loaded.
func (t *MachineTemplate) BrowserRefusal() string {
	return LabNetwork{Machines: MainMachineOn(t)}.RefusedBy(terminalModels.BrowserCapabilities())
}

// BuildsOn is whether a runtime that can do c builds the template's machine:
// a virtual machine needs VMs, extra disks need ExtraDisks.
func (t *MachineTemplate) BuildsOn(c terminalModels.Capabilities) bool {
	return (t.InstanceKind != InstanceKindVM || c.VMs) && (len(t.Disks) == 0 || c.ExtraDisks)
}

// RunsOnImage is whether the template runs on image. A template that names
// images (CompatibleInstanceTypes) runs on one of them, or on any image of
// one's package family (its own os_type, else the template's): a server's
// image names are its own, but its family tells what the machine needs. A
// name whose family nobody declared is taken as compatible: the template says
// nothing the image contradicts. A template naming no image runs on any image
// of its family (AcceptsOsType).
func (t *MachineTemplate) RunsOnImage(image terminalModels.RuntimeImage) bool {
	if len(t.CompatibleInstanceTypes) == 0 {
		return t.AcceptsOsType(image.OsType)
	}
	return slices.ContainsFunc(t.CompatibleInstanceTypes, func(c ScenarioInstanceType) bool {
		family := cmp.Or(c.OsType, t.OsType)
		return strings.EqualFold(c.InstanceType, image.Name) || family == "" || family == image.OsType
	})
}
