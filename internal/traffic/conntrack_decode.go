package traffic

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"time"
)

// Netlink & NFCT protocol constants (Linux uapi/linux/netfilter/nfnetlink_conntrack.h).
const (
	nlmsgHeaderLen = 16
	nfgenMsgLen    = 4
	nlaHeaderLen   = 4

	nfnlSubsysCTNetlink    = 1
	ipctnlMsgCTDelete      = 2
	nfnlGrpConntrackDestry = 4

	nlaAttrTypeMask = 0x3fff

	ctaTupleOrig    = 1
	ctaTupleReply   = 2
	ctaCountersOrig = 7
	ctaCountersRply = 8

	ctaTupleIP    = 1
	ctaTupleProto = 2

	ctaIPv4Src = 1
	ctaIPv4Dst = 2
	ctaIPv6Src = 3
	ctaIPv6Dst = 4

	ctaProtoNum     = 1
	ctaProtoSrcPort = 2
	ctaProtoDstPort = 3

	ctaCountersPackets   = 1
	ctaCountersBytes     = 2
	ctaCounters32Packets = 3
	ctaCounters32Bytes   = 4
)

// ConntrackEvent represents a decoded NFNLGRP_CONNTRACK_DESTROY connection accounting event.
type ConntrackEvent struct {
	Proto      string
	SrcIP      net.IP
	DstIP      net.IP
	SrcPort    uint16
	DstPort    uint16
	OrigBytes  uint64
	ReplyBytes uint64
}

// DecodeConntrackDestroyMessages decodes one or more Netlink NFCT_DESTROY messages from a raw recv buffer.
// This decoder is pure Go and cross-platform so it can be unit tested on macOS/Windows/Linux alike.
func DecodeConntrackDestroyMessages(buf []byte) ([]ConntrackEvent, error) {
	var events []ConntrackEvent
	offset := 0
	for offset+nlmsgHeaderLen <= len(buf) {
		msgLen := int(binary.NativeEndian.Uint32(buf[offset : offset+4]))
		msgType := binary.NativeEndian.Uint16(buf[offset+4 : offset+6])

		if msgLen < nlmsgHeaderLen || offset+msgLen > len(buf) {
			return events, errors.New("truncated netlink message")
		}

		subsys := msgType >> 8
		cmd := msgType & 0xff
		if subsys == nfnlSubsysCTNetlink && cmd == ipctnlMsgCTDelete {
			payloadStart := offset + nlmsgHeaderLen
			if payloadStart+nfgenMsgLen <= offset+msgLen {
				attrs := buf[payloadStart+nfgenMsgLen : offset+msgLen]
				if ev, ok := decodeConntrackAttrs(attrs); ok {
					events = append(events, ev)
				}
			}
		}

		aligned := align4(msgLen)
		if aligned <= 0 {
			break
		}
		offset += aligned
	}
	return events, nil
}

func decodeConntrackAttrs(data []byte) (ConntrackEvent, bool) {
	var ev ConntrackEvent
	var hasTuple bool

	iterNetlinkAttrs(data, func(attrType uint16, payload []byte) {
		switch attrType {
		case ctaTupleOrig:
			if decodeTuple(payload, &ev) {
				hasTuple = true
			}
		case ctaCountersOrig:
			ev.OrigBytes = decodeCountersBytes(payload)
		case ctaCountersRply:
			ev.ReplyBytes = decodeCountersBytes(payload)
		}
	})

	if !hasTuple || ev.SrcIP == nil {
		return ConntrackEvent{}, false
	}
	if ev.Proto == "" {
		ev.Proto = "other"
	}
	return ev, true
}

func decodeTuple(data []byte, ev *ConntrackEvent) bool {
	var gotIP bool
	iterNetlinkAttrs(data, func(attrType uint16, payload []byte) {
		switch attrType {
		case ctaTupleIP:
			iterNetlinkAttrs(payload, func(ipType uint16, ipBytes []byte) {
				switch ipType {
				case ctaIPv4Src:
					if len(ipBytes) == 4 {
						ip := make(net.IP, 4)
						copy(ip, ipBytes)
						ev.SrcIP = ip
						gotIP = true
					}
				case ctaIPv4Dst:
					if len(ipBytes) == 4 {
						ip := make(net.IP, 4)
						copy(ip, ipBytes)
						ev.DstIP = ip
					}
				case ctaIPv6Src:
					if len(ipBytes) == 16 {
						ip := make(net.IP, 16)
						copy(ip, ipBytes)
						ev.SrcIP = ip
						gotIP = true
					}
				case ctaIPv6Dst:
					if len(ipBytes) == 16 {
						ip := make(net.IP, 16)
						copy(ip, ipBytes)
						ev.DstIP = ip
					}
				}
			})
		case ctaTupleProto:
			iterNetlinkAttrs(payload, func(pType uint16, pBytes []byte) {
				switch pType {
				case ctaProtoNum:
					if len(pBytes) >= 1 {
						ev.Proto = protoNumToName(pBytes[0])
					}
				case ctaProtoSrcPort:
					if len(pBytes) >= 2 {
						ev.SrcPort = binary.BigEndian.Uint16(pBytes[:2])
					}
				case ctaProtoDstPort:
					if len(pBytes) >= 2 {
						ev.DstPort = binary.BigEndian.Uint16(pBytes[:2])
					}
				}
			})
		}
	})
	return gotIP
}

func decodeCountersBytes(data []byte) uint64 {
	var out uint64
	iterNetlinkAttrs(data, func(attrType uint16, payload []byte) {
		switch attrType {
		case ctaCountersBytes:
			if len(payload) >= 8 {
				out = binary.BigEndian.Uint64(payload[:8])
			}
		case ctaCounters32Bytes:
			if len(payload) >= 4 && out == 0 {
				out = uint64(binary.BigEndian.Uint32(payload[:4]))
			}
		}
	})
	return out
}

func iterNetlinkAttrs(data []byte, fn func(attrType uint16, payload []byte)) {
	offset := 0
	for offset+nlaHeaderLen <= len(data) {
		nlaLen := int(binary.NativeEndian.Uint16(data[offset : offset+2]))
		nlaType := binary.NativeEndian.Uint16(data[offset+2 : offset+4])
		if nlaLen < nlaHeaderLen || offset+nlaLen > len(data) {
			break
		}
		payload := data[offset+nlaHeaderLen : offset+nlaLen]
		fn(nlaType&nlaAttrTypeMask, payload)

		step := align4(nlaLen)
		if step <= 0 {
			break
		}
		offset += step
	}
}

func align4(n int) int {
	return (n + 3) &^ 3
}

func protoNumToName(num uint8) string {
	switch num {
	case 6:
		return "tcp"
	case 17:
		return "udp"
	case 1:
		return "icmp"
	case 58:
		return "icmpv6"
	default:
		return fmt.Sprintf("ip/%d", num)
	}
}

// RecordConntrackEvent filters loopback and active 3x-ui inbound ports,
// then folds a decoded conntrack destroy event into the in-memory aggregator.
func RecordConntrackEvent(agg *BucketAggregator, ev ConntrackEvent, isInboundPort func(port int) bool, now time.Time) bool {
	if agg == nil || (ev.OrigBytes == 0 && ev.ReplyBytes == 0) {
		return false
	}
	if ev.SrcIP == nil || ev.SrcIP.IsLoopback() || (ev.DstIP != nil && ev.DstIP.IsLoopback()) {
		return false
	}
	if isInboundPort != nil && ev.DstPort > 0 && isInboundPort(int(ev.DstPort)) {
		return false
	}
	srcIP := ev.SrcIP.String()
	proto := ev.Proto
	if proto == "" {
		proto = "other"
	}
	target := fmt.Sprintf("%s/%d", proto, ev.DstPort)
	itemKey := fmt.Sprintf("%s:%d|%s", proto, ev.DstPort, srcIP)
	agg.Record(TopItemDelta{
		Category:   CategoryHostConntrack,
		ItemKey:    itemKey,
		SourceIP:   srcIP,
		DstPort:    int(ev.DstPort),
		Proto:      proto,
		Target:     target,
		RxBytes:    int64(ev.OrigBytes),
		TxBytes:    int64(ev.ReplyBytes),
		TotalBytes: int64(ev.OrigBytes + ev.ReplyBytes),
		ConnCount:  1,
		SeenAt:     now,
	})
	return true
}
