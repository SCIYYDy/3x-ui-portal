package xui

import "encoding/json"

// Only editable panel metadata belongs in a mutation. In particular, never
// echo the server's ID, clientStats, or other read-only projection fields.
func InboundPanelOptions(fields map[string]json.RawMessage) map[string]json.RawMessage {
	options := make(map[string]json.RawMessage)
	for _, key := range []string{"tag", "trafficReset", "trafficResetDay", "preserveClientTraffic",
		"lastTrafficResetTime", "nodeId", "shareAddrStrategy", "shareAddr", "subSortIndex", "excludeFromSub", "disableFlow"} {
		if value, ok := fields[key]; ok {
			options[key] = value
		}
	}
	return options
}

func (mut InboundMutation) MarshalJSON() ([]byte, error) {
	type wire InboundMutation
	raw, err := json.Marshal(wire(mut))
	if err != nil || len(mut.PanelOptions) == 0 {
		return raw, err
	}
	fields := InboundPanelOptions(mut.PanelOptions)
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	return json.Marshal(fields)
}

func InboundSupportsSniffing(protocol string) bool {
	return protocol != "mtproto" && protocol != "amneziawg" && protocol != "tuic"
}
