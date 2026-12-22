package embedserver

import "strings"

// llamaDevice identifies one ggml device (GPU or CPU) and its backend name.
type llamaDevice struct {
	handle  uintptr
	name    string
	backend string
	buffer  uintptr
	isCPU   bool
	reason  error
}

func (d llamaDevice) placement() string {
	if d.isCPU {
		if d.reason == nil {
			return "CPU (llama.cpp)"
		}
		// Joined errors and native logs can span lines; keep the notice to one.
		reason := strings.Join(strings.Fields(d.reason.Error()), " ")
		return "CPU (llama.cpp) because no GPU could run it: " + reason
	}
	return "GPU " + d.name + " (llama.cpp " + d.backend + ")"
}
