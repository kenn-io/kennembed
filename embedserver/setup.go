package embedserver

import (
	"cmp"
	"context"
	"runtime"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/mem"
	"go.kenn.io/kennembed/internal/apps"
	"go.kenn.io/kennembed/internal/lab"
	"go.kenn.io/kit/embedlocal"
	"go.kenn.io/kit/embedlocal/embedgpu"
)

// setupInfo is what the chooser needs to know before anyone picks a model.
type setupInfo struct {
	// Hardware is the published benchmark machine closest to this one, and
	// Device what this one is. Their speeds can differ a lot.
	Hardware, Device string
	// Memory is what a model has to fit in: the first NVIDIA card, or RAM
	// when the processor or an integrated GPU runs it. Zero means unknown.
	Memory uint64
	// Ollama lists downloads that Kennembed can run without another copy.
	Ollama []ollamaModel
	Apps   []appSetup
}

type appSetup struct {
	App string
	apps.Setup
	// Title is empty for a model without published measurements.
	Title string
	// Problem says why the app cannot be read.
	Problem string
}

func (d *dashboard) setup(ctx context.Context) setupInfo {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var gpu embedgpu.Report
	if m, ok := d.handler.engine.(*models); ok {
		gpu = m.env.probe
	}
	var ram uint64
	if v, err := mem.VirtualMemoryWithContext(ctx); err == nil {
		ram = v.Total
	}
	out := closestHardware(runtime.GOOS, gpu, ram)
	if out.Device == "" {
		if info, err := cpu.InfoWithContext(ctx); err == nil && len(info) > 0 {
			out.Device = info[0].ModelName
		}
	}
	out.Ollama = ollamaModels()
	out.Apps = make([]appSetup, len(apps.Names()))
	var wg sync.WaitGroup
	for i, name := range apps.Names() {
		wg.Go(func() {
			current, err := apps.Current(ctx, name)
			out.Apps[i] = appSetup{App: name, Setup: current, Title: lab.ModelTitle(current.Model)}
			if err != nil {
				out.Apps[i].Problem = err.Error()
			}
		})
	}
	wg.Wait()
	return out
}

func closestHardware(goos string, gpu embedgpu.Report, ram uint64) setupInfo {
	if goos == "darwin" {
		return setupInfo{Hardware: embedlocal.HardwareM4, Memory: ram}
	}
	// ggml-cuda and SupportsLlamaCUDA select CUDA ordinal zero.
	if cards := gpu.NVIDIA.Devices; len(cards) > 0 && cards[0].Index == 0 {
		card := cards[0]
		hardware := embedlocal.HardwareA4000
		// The benchmark cards hold 4 GB and 16 GB.
		if card.MemoryBytes > 0 && card.MemoryBytes <= 6<<30 {
			hardware = embedlocal.HardwareT600
		}
		return setupInfo{Hardware: hardware, Memory: card.MemoryBytes, Device: cmp.Or(card.Name, "local GPU")}
	}
	if len(gpu.Vendors) > 0 {
		// The probe does not read other vendors' memory.
		return setupInfo{Hardware: embedlocal.HardwareA4000, Device: "local GPU"}
	}
	return setupInfo{Hardware: embedlocal.HardwareCPU, Memory: ram}
}
