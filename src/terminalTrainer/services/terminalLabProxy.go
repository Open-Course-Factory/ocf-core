package services

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"soli/formations/src/terminalTrainer/dto"
	"soli/formations/src/utils"
)

// ErrLabRunStarting is tt-backend refusing a lab run while another run of the
// same key is being created: the learner retries once it is done.
var ErrLabRunStarting = errors.New("a lab is already starting for you: retry in a moment")

// createLab asks tt-backend for a lab run (POST /1.0/labs): every machine a
// session, all or nothing, within the timeout a lone session gets. A refusal
// for the key's budget comes back as a *BudgetRejection.
func (p *terminalProxyClient) createLab(backend string, body map[string]any, userAPIKey string) (*dto.TTLabResponse, error) {
	endpoint := fmt.Sprintf("%s/%s/labs", p.baseURL, p.apiVersion)
	if backend != "" {
		endpoint += "?backend=" + url.QueryEscape(backend)
	}
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(userAPIKey), utils.WithTimeout(sessionCreateTimeout))

	resp, err := utils.MakeExternalAPIRequest("Terminal Trainer", "POST", endpoint, body, opts)
	if refusal := keyBudgetRefusalIn(resp); refusal != nil {
		return nil, refusal
	}
	if resp != nil && resp.StatusCode == http.StatusTooManyRequests {
		return nil, ErrLabRunStarting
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

// deleteLab deletes a lab run (DELETE /1.0/labs/{id}): every machine, then
// its switches.
func (p *terminalProxyClient) deleteLab(labRunID, userAPIKey string) error {
	endpoint := fmt.Sprintf("%s/%s/labs/%s", p.baseURL, p.apiVersion, url.PathEscape(labRunID))
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(userAPIKey))
	_, err := utils.MakeExternalAPIRequest("Terminal Trainer", "DELETE", endpoint, nil, opts)
	return err
}

// setLabPort plugs a machine's port into its switch, or unplugs it.
func (p *terminalProxyClient) setLabPort(labRunID, machine, port string, connected bool, userAPIKey string) error {
	endpoint := fmt.Sprintf("%s/%s/labs/%s/machines/%s/nics/%s", p.baseURL, p.apiVersion,
		url.PathEscape(labRunID), url.PathEscape(machine), url.PathEscape(port))
	opts := utils.DefaultHTTPClientOptions()
	utils.ApplyOptions(&opts, utils.WithAPIKey(userAPIKey))
	_, err := utils.MakeExternalAPIRequest("Terminal Trainer", "POST", endpoint, map[string]any{"connected": connected}, opts)
	return err
}
