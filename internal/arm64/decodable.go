package arm64

// Decodable reports whether every CPU here implements the instruction encoding raw:
// those that only some have are for Needs.
// It is the filter the differential test uses to pick candidate encodings
// (there is no point comparing an instruction the interpreter rejects, since
// the rejection is itself the reported behavior), and it lets tooling census a
// binary for instructions this CPU would refuse.
func Decodable(raw uint32) bool {
	var in inst
	decode(&in, raw, 0)
	return in.fn != nil
}

// Needs gives the features a CPU must have for raw to exist, for the instructions that
// not every CPU here has. It is 0 for the others.
func Needs(raw uint32) Features {
	c := CPU{features: AllFeatures}
	var in inst
	if need := c.decodeNewer(&in, raw); in.fn != nil && !Decodable(raw) {
		return need
	}
	return 0
}
