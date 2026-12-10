package models

// LabPort is a port of a machine of a lab run: the switch its cable plugs
// into, on which VLANs, and whether the cable is plugged in.
type LabPort struct {
	Port        string `json:"port"`
	Switch      string `json:"switch"`
	Vlan        int    `json:"vlan,omitempty"`
	TaggedVlans []int  `json:"tagged_vlans,omitempty"`
	Connected   bool   `json:"connected"`
}
