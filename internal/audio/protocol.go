package audio

import "encoding/binary"

// UnwrapBinary strips the binary protocol header used by xiaozhi-esp32 firmware.
//
//	v1: raw opus payload
//	v2: version(2) type(2) reserved(4) timestamp(4) payload_size(4) payload
//	v3: type(1) reserved(1) payload_size(2) payload
func UnwrapBinary(version int, b []byte) []byte {
	switch version {
	case 2:
		if len(b) < 16 {
			return nil
		}
		size := int(binary.BigEndian.Uint32(b[12:16]))
		if 16+size > len(b) {
			return b[16:]
		}
		return b[16 : 16+size]
	case 3:
		if len(b) < 4 {
			return nil
		}
		size := int(binary.BigEndian.Uint16(b[2:4]))
		if 4+size > len(b) {
			return b[4:]
		}
		return b[4 : 4+size]
	default:
		return b
	}
}

// WrapBinary adds the header for the given protocol version to an outgoing audio packet.
func WrapBinary(version int, payload []byte, timestamp uint32) []byte {
	switch version {
	case 2:
		out := make([]byte, 16+len(payload))
		binary.BigEndian.PutUint16(out[0:2], 2)
		binary.BigEndian.PutUint16(out[2:4], 0)
		binary.BigEndian.PutUint32(out[8:12], timestamp)
		binary.BigEndian.PutUint32(out[12:16], uint32(len(payload)))
		copy(out[16:], payload)
		return out
	case 3:
		out := make([]byte, 4+len(payload))
		binary.BigEndian.PutUint16(out[2:4], uint16(len(payload)))
		copy(out[4:], payload)
		return out
	default:
		return payload
	}
}
