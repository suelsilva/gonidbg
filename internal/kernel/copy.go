package kernel

// fileCopier copies open files, each once: those that descriptors made by dup, messages on
// their way and locks have in common stay in common.
type fileCopier map[*openFile]*openFile

func (seen fileCopier) file(f *openFile) *openFile {
	if f == nil {
		return nil
	}
	if cp := seen[f]; cp != nil {
		return cp
	}
	cp := *f
	seen[f] = &cp
	cp.binder = f.binder.clone()
	if cp.sock = f.sock.clone(); cp.sock != nil {
		for i := range cp.sock.inbox {
			if w := cp.sock.inbox[i].with; w != nil {
				cp.sock.inbox[i].with = seen.attachment(w)
			}
		}
	}
	return &cp
}

func (seen fileCopier) list(in []*openFile) []*openFile {
	out := make([]*openFile, len(in))
	for i, f := range in {
		out[i] = seen.file(f)
	}
	return out
}

func (seen fileCopier) table(in map[int32]*openFile) map[int32]*openFile {
	if in == nil {
		return nil
	}
	out := make(map[int32]*openFile, len(in))
	for fd, f := range in {
		out[fd] = seen.file(f)
	}
	return out
}

func (seen fileCopier) attachment(w *attachment) *attachment {
	cp := *w
	cp.files = seen.list(w.files)
	return &cp
}

func (seen fileCopier) controls(in map[int]*sideband) map[int]*sideband {
	if in == nil {
		return nil
	}
	out := make(map[int]*sideband, len(in))
	for queue, s := range in {
		cp := &sideband{read: s.read}
		for i := range s.list {
			cp.list = append(cp.list, *seen.attachment(&s.list[i]))
		}
		out[queue] = cp
	}
	return out
}

func (seen fileCopier) locks(in []fileLock) []fileLock {
	out := append([]fileLock(nil), in...)
	for i := range out {
		out[i].file = seen.file(out[i].file)
	}
	return out
}

func (seen fileCopier) whole(in []wholeLock) []wholeLock {
	out := append([]wholeLock(nil), in...)
	for i := range out {
		out[i].file = seen.file(out[i].file)
	}
	return out
}
