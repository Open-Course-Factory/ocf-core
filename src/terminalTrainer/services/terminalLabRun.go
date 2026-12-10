package services

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	paymentModels "soli/formations/src/payment/models"
	scenarioModels "soli/formations/src/scenarios/models"
	"soli/formations/src/terminalTrainer/dto"
	"soli/formations/src/terminalTrainer/models"
	"soli/formations/src/utils"
)

// StartLabRun starts a lab run: every machine goes through what a lone
// session goes through (prepareComposedSession), on the main machine's host,
// ephemeral; their summed size passes one budget check; tt-backend creates
// them all or none (POST /1.0/labs). Each machine gets a terminal row of the
// run (Terminal.LabRunID, LabMachine). Any failure leaves no row counting.
// It answers the main machine's session, as starting a lone session does.
func (c *terminalComposer) StartLabRun(userID string, run dto.LabRunInput, plan *paymentModels.SubscriptionPlan) (*dto.TerminalSessionResponse, error) {
	if len(run.Machines) == 0 {
		return nil, fmt.Errorf("a lab run needs at least one machine")
	}
	inputs, orgID, err := c.prepareLabMachines(userID, run.Machines, plan)
	if err != nil {
		return nil, err
	}
	unplugCutInternetPorts(&run, inputs)
	if err := c.requireRoomForLabRun(plan, inputs); err != nil {
		return nil, err
	}
	userKey, err := c.activeUserKey(userID)
	if err != nil {
		return nil, err
	}
	reservations, rejection, err := c.reserveBudget(userID, orgID, plan, userKey, inputs)
	if err != nil {
		return nil, err
	}
	if rejection != nil {
		return nil, withLabShortfall(rejection, inputs)
	}
	body := labRunBody(run, inputs, plan)
	created, err := withKeyBudgetRetry(c.syncKeyBudget, userID, func() (*dto.TTLabResponse, error) {
		return c.server.createLab(inputs[0].Backend, body, userKey.APIKey, sessionCreateTimeout+extraLabCreateTime(len(inputs)))
	})
	if err != nil {
		c.releaseReservations(reservations)
		return nil, withLabShortfall(err, inputs)
	}
	if err := c.finalizeLabRun(reservations, run, created); err != nil {
		c.releaseReservations(reservations)
		if delErr := c.server.DeleteRun(RunRef{LabRunID: created.LabID, UserAPIKey: userKey.APIKey}); delErr != nil {
			utils.Warn("failed to delete lab run %s after its rows could not be written: %v", created.LabID, delErr)
		}
		return nil, err
	}
	return c.startedSessionResponse(reservations[0], inputs[0].DistributionPrefix), nil
}

// withLabShortfall gives a budget refusal of the run, ocf-core's or
// tt-backend's for the key, the run's shortfall (LabBudgetShortfall), so both
// are answered alike; any other error is returned as is. tt-backend's says
// nothing of what remains: none of the run's machines fits there.
func withLabShortfall(err error, inputs []dto.CreateComposedSessionInput) error {
	var rejection *BudgetRejection
	if errors.As(err, &rejection) {
		rejection.Lab = labBudgetShortfall(inputs, rejection)
	}
	return err
}

// labBudgetShortfall weighs the run's largest machine, by the sizes the
// budget check summed, against what the rejection says remains.
func labBudgetShortfall(inputs []dto.CreateComposedSessionInput, rejection *BudgetRejection) *LabBudgetShortfall {
	largest := slices.MaxFunc(inputs, func(a, b dto.CreateComposedSessionInput) int {
		return cmp.Or(cmp.Compare(a.SizeMemoryMB, b.SizeMemoryMB), cmp.Compare(a.SizeCPU, b.SizeCPU))
	})
	return &LabBudgetShortfall{
		Machines: len(inputs),
		Fits:     min(timesIn(rejection.RemainingCPU, largest.SizeCPU), timesIn(rejection.RemainingMemoryMB, largest.SizeMemoryMB)),
		Size:     strings.ToUpper(largest.Size),
	}
}

// timesIn is how many times need fits in remaining; need 0 never limits.
func timesIn(remaining, need int) int {
	if need <= 0 {
		return math.MaxInt
	}
	return max(remaining, 0) / need
}

// prepareLabMachines prepares every machine as a lone session, ephemeral, on
// the host the first one lands on: a run lives on one host. It answers the
// organization the run is launched in, the main machine's.
func (c *terminalComposer) prepareLabMachines(userID string, machines []dto.LabRunMachine, plan *paymentModels.SubscriptionPlan) ([]dto.CreateComposedSessionInput, *uuid.UUID, error) {
	inputs := make([]dto.CreateComposedSessionInput, 0, len(machines))
	var mainOrgID *uuid.UUID
	for i, machine := range machines {
		input := machine.Session
		input.PersistenceMode = PersistenceModeEphemeral
		if i > 0 {
			input.Backend = inputs[0].Backend
		}
		prepared, orgID, err := c.prepareComposedSession(userID, input, plan)
		if err != nil {
			return nil, nil, fmt.Errorf("machine %s: %w", machine.Name, err)
		}
		if i == 0 {
			mainOrgID = orgID
		}
		inputs = append(inputs, prepared)
	}
	return inputs, mainOrgID, nil
}

// requireRoomForLabRun refuses a run whose machines, together, do not fit the
// host they were all placed on (pickHost weighed each alone).
func (c *terminalComposer) requireRoomForLabRun(plan *paymentModels.SubscriptionPlan, inputs []dto.CreateComposedSessionInput) error {
	sizes := make([]string, 0, len(inputs))
	for _, input := range inputs {
		sizes = append(sizes, input.Size)
	}
	for _, load := range c.proxy.currentHostLoads([]string{inputs[0].Backend}) {
		if !sizesFit(plan, sizes, load.Metrics) {
			return fmt.Errorf("%w: the lab's %d machines together", ErrNoBackendCapacity, len(inputs))
		}
	}
	return nil
}

// unplugCutInternetPorts leaves the internet switch out of every machine whose
// learner a trainer cut (the cut prepareComposedSession found): tt-backend
// refuses an internet port on a machine without the network.
func unplugCutInternetPorts(run *dto.LabRunInput, inputs []dto.CreateComposedSessionInput) {
	internet := map[string]bool{}
	for _, sw := range run.Switches {
		internet[sw.Name] = sw.Kind == scenarioModels.SwitchKindInternet
	}
	for i := range run.Machines {
		if inputs[i].NetworkDisabled {
			run.Machines[i].NICs = slices.DeleteFunc(slices.Clone(run.Machines[i].NICs), func(nic dto.LabRunNIC) bool { return internet[nic.Switch] })
		}
	}
}

// labRunBody is tt-backend's LabRequest: each machine its session's request,
// named after the machine (tt-backend's machine name is the field a lone
// session's name takes), with its ports.
func labRunBody(run dto.LabRunInput, inputs []dto.CreateComposedSessionInput, plan *paymentModels.SubscriptionPlan) map[string]any {
	machines := make([]map[string]any, 0, len(inputs))
	for i, input := range inputs {
		body := composedSessionBody(input, plan)
		body["name"] = run.Machines[i].Name
		if len(run.Machines[i].NICs) > 0 {
			body["nics"] = run.Machines[i].NICs
		}
		machines = append(machines, body)
	}
	switches := run.Switches
	if switches == nil {
		switches = []dto.LabRunSwitch{}
	}
	return map[string]any{"switches": switches, "machines": machines}
}

// finalizeLabRun turns each machine's reservation into its running session.
func (c *terminalComposer) finalizeLabRun(reservations []*models.Terminal, run dto.LabRunInput, created *dto.TTLabResponse) error {
	sessions := make(map[string]dto.TTLabSession, len(created.Sessions))
	for _, session := range created.Sessions {
		sessions[session.Name] = session
	}
	for i, reservation := range reservations {
		name := run.Machines[i].Name
		session, ok := sessions[name]
		if !ok || session.SessionID == "" {
			return fmt.Errorf("tt-backend answered no session for machine %s", name)
		}
		warnIfFinalizedAfterTTL(reservation)
		reservation.SessionID = session.SessionID
		reservation.State = models.StateRunning
		reservation.ExpiresAt = time.Unix(session.ExpiresAt, 0)
		reservation.Backend = session.Backend
		reservation.LabRunID = created.LabID
		reservation.LabMachine = name
		reservation.TemplateBuild = session.AppliedConfig.TemplateBuild
		if err := c.repository.FinalizeReservation(reservation); err != nil {
			return fmt.Errorf("failed to finalize machine %s: %w", name, err)
		}
	}
	return nil
}

func (c *terminalComposer) releaseReservations(reservations []*models.Terminal) {
	for _, reservation := range reservations {
		c.releaseReservation(reservation.ID)
	}
}
