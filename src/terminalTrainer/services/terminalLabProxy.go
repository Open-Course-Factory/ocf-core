package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"soli/formations/src/terminalTrainer/dto"
	"soli/formations/src/utils"
)

// ErrLabRunStarting is tt-backend refusing a lab run while another run of the
// same key is being created: the learner retries once it is done.
var ErrLabRunStarting = errors.New("a lab is already starting for you: retry in a moment")

// ErrLabGone is tt-backend no longer having the lab, its machine or its port.
var ErrLabGone = errors.New("this lab is no longer running")

// RewiringUnsupported is tt-backend refusing a lab cable cut because the
// run's backend runs Incus older than 6.21 (its 409 cable_cut_unsupported):
// Message is its own words, naming the server's version.
type RewiringUnsupported struct {
	Message string
}

func (e *RewiringUnsupported) Error() string {
	return e.Message
}

// LabRunRefused is tt-backend refusing a lab run it cannot build (its 400):
// Reason is its own words, safe to show the learner.
type LabRunRefused struct {
	Reason string
}

func (e *LabRunRefused) Error() string {
	return "tt-backend refused the lab: " + e.Reason
}

// maxLabRefusalLength bounds the tt-backend words shown to the learner.
const maxLabRefusalLength = 300

// createLab asks tt-backend for a lab run (POST /1.0/labs): every machine a
// session, all or nothing, within timeout. A refusal
// the learner can act on comes back as labRunRefusalIn reads it.
func (p *terminalProxyClient) createLab(backend string, body map[string]any, userAPIKey string, timeout time.Duration) (*dto.TTLabResponse, error) {
	endpoint := fmt.Sprintf("%s/%s/labs", p.baseURL, p.apiVersion)
	if backend != "" {
		endpoint += "?backend=" + url.QueryEscape(backend)
	}
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(userAPIKey), utils.WithTimeout(timeout))

	resp, err := utils.MakeExternalAPIRequest("Terminal Trainer", "POST", endpoint, body, opts)
	if refusal := labRunRefusalIn(resp); refusal != nil {
		return nil, refusal
	}
	if err != nil {
		return nil, err
	}
	var created dto.TTLabResponse
	if err := resp.DecodeLastJSON(&created); err != nil {
		return nil, utils.ExternalAPIError("Terminal Trainer", "decode response", err)
	}
	return &created, nil
}

// labRunRefusalIn reads the answers of tt-backend that refuse a lab run for a
// reason the learner or the caller can act on (a lost template build, in
// tt-backend's words, which name it), nil for any other answer.
func labRunRefusalIn(resp *utils.HTTPResponse) error {
	if refusal := keyBudgetRefusalIn(resp); refusal != nil {
		return refusal
	}
	if resp == nil {
		return nil
	}
	var answer struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(resp.Body, &answer)
	switch {
	case labTemplateBuildMissingIn(resp):
		return fmt.Errorf("%w: %s", ErrTemplateBuildMissing, shownRefusal(strings.TrimSpace(string(resp.Body))))
	case resp.StatusCode == http.StatusTooManyRequests && answer.Error == "lab_run_in_progress":
		return ErrLabRunStarting
	case resp.StatusCode == http.StatusServiceUnavailable:
		return fmt.Errorf("%w: tt-backend answered 503", ErrNoBackendCapacity)
	case resp.StatusCode == http.StatusBadRequest && answer.Error != "":
		return &LabRunRefused{Reason: shownRefusal(answer.Error)}
	}
	return nil
}

// labTemplateBuildMissingIn reads tt-backend's 409 template_build_missing for
// a lab run, which names the machine first: "machine \"router\":
// template_build_missing: …" (templateBuildMissingIn reads a lone session's).
func labTemplateBuildMissingIn(resp *utils.HTTPResponse) bool {
	return resp.StatusCode == http.StatusConflict && strings.Contains(string(resp.Body), "template_build_missing")
}

// shownRefusal is tt-backend's refusal as the learner may read it: printable
// characters only, bounded.
func shownRefusal(reason string) string {
	printable := strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, reason)
	if runes := []rune(printable); len(runes) > maxLabRefusalLength {
		return string(runes[:maxLabRefusalLength]) + "…"
	}
	return printable
}

// deleteLab deletes a lab run (DELETE /1.0/labs/{id}): every machine, then
// its switches.
func (p *terminalProxyClient) deleteLab(labRunID, userAPIKey string) error {
	endpoint := fmt.Sprintf("%s/%s/labs/%s", p.baseURL, p.apiVersion, url.PathEscape(labRunID))
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(userAPIKey))
	_, err := utils.MakeExternalAPIRequest("Terminal Trainer", "DELETE", endpoint, nil, opts)
	return err
}

// labState reads the state of every port of a lab run, and whether its
// backend can cut them (GET /1.0/labs/{id}).
func (p *terminalProxyClient) labState(labRunID, userAPIKey string) (*dto.LabState, error) {
	endpoint := fmt.Sprintf("%s/%s/labs/%s", p.baseURL, p.apiVersion, url.PathEscape(labRunID))
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(userAPIKey))
	resp, err := utils.MakeExternalAPIRequest("Terminal Trainer", "GET", endpoint, nil, opts)
	if err != nil {
		return nil, err
	}
	var state dto.LabState
	if err := resp.DecodeJSON(&state); err != nil {
		return nil, utils.ExternalAPIError("Terminal Trainer", "decode lab state", err)
	}
	return &state, nil
}

// setLabPort plugs a machine's port into its switch, or unplugs it.
func (p *terminalProxyClient) setLabPort(labRunID, machine, port string, connected bool, userAPIKey string) error {
	endpoint := fmt.Sprintf("%s/%s/labs/%s/machines/%s/nics/%s", p.baseURL, p.apiVersion,
		url.PathEscape(labRunID), url.PathEscape(machine), url.PathEscape(port))
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(userAPIKey))
	resp, err := utils.MakeExternalAPIRequest("Terminal Trainer", "POST", endpoint, map[string]any{"connected": connected}, opts)
	if resp != nil && resp.StatusCode == http.StatusNotFound {
		return ErrLabGone
	}
	if refusal := rewiringRefusalIn(resp); refusal != nil {
		return refusal
	}
	return err
}

// rewiringRefusalIn reads tt-backend's refusal of a cable cut on a backend
// too old to cut it as a real cable, nil for any other answer.
func rewiringRefusalIn(resp *utils.HTTPResponse) error {
	if resp == nil || resp.StatusCode != http.StatusConflict {
		return nil
	}
	var answer struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if json.Unmarshal(resp.Body, &answer) != nil || answer.Code != "cable_cut_unsupported" {
		return nil
	}
	return &RewiringUnsupported{Message: shownRefusal(answer.Error)}
}
