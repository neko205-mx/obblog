package web

import (
	"context"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"obblog/internal/events"
)

// pluginEventWorker delivers committed events asynchronously so a slow plugin
// never delays the save or publish request that produced the event. The queue
// is bounded; overflowing events are dropped with a log instead of blocking.
type pluginEventWorker struct {
	app       *App
	queue     chan events.Event
	stop      chan struct{}
	done      chan struct{}
	closeMu   sync.Once
	delivered atomic.Int64
	failed    atomic.Int64
	dropped   atomic.Int64
}

func (a *App) startPluginEvents() {
	if a.events == nil || a.pluginEvents != nil {
		return
	}
	worker := &pluginEventWorker{
		app: a, queue: make(chan events.Event, maxPluginEventQueue),
		stop: make(chan struct{}), done: make(chan struct{}),
	}
	a.pluginEvents = worker
	a.events.Subscribe(worker)
	go worker.run()
}

func (a *App) stopPluginEvents() {
	if a.pluginEvents == nil {
		return
	}
	a.pluginEvents.close()
}

func (w *pluginEventWorker) Receive(event events.Event) {
	select {
	case w.queue <- event:
	default:
		w.dropped.Add(1)
		log.Printf("plugin event queue full; dropped %s", event.Type)
	}
}

func (a *App) pluginEventStats() map[string]int64 {
	stats := map[string]int64{"delivered": 0, "failed": 0, "dropped": 0}
	if a.pluginEvents == nil {
		return stats
	}
	stats["delivered"] = a.pluginEvents.delivered.Load()
	stats["failed"] = a.pluginEvents.failed.Load()
	stats["dropped"] = a.pluginEvents.dropped.Load()
	return stats
}

func (w *pluginEventWorker) run() {
	defer close(w.done)
	for {
		select {
		case event := <-w.queue:
			w.deliver(event)
		case <-w.stop:
			return
		}
	}
}

func (w *pluginEventWorker) close() {
	w.closeMu.Do(func() {
		close(w.stop)
		<-w.done
	})
}

func (w *pluginEventWorker) deliver(event events.Event) {
	entries, err := w.app.pluginCatalog()
	if err != nil {
		log.Printf("plugin event %s: %v", event.Type, err)
		return
	}
	for _, entry := range entries {
		if entry.Error != "" {
			continue
		}
		capability, ok := entry.Manifest.eventCapability(event.Type)
		if !ok {
			continue
		}
		if w.app.publications == nil {
			continue
		}
		if record, _, stateErr := w.app.publications.PluginRecord(entry.ID); stateErr != nil || !record.Authorized || !record.Enabled {
			continue
		}
		input := map[string]any{"event": event}
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(entry.Manifest.timeout())*time.Millisecond+100*time.Millisecond)
		result, callErr := w.app.callPlugin(ctx, entry, capability, input)
		cancel()
		if callErr != nil {
			w.failed.Add(1)
			log.Printf("plugin %s event %s failed: %v", entry.ID, event.Type, callErr)
			continue
		}
		if checkErr := validatePluginObjectOutput(result, maxPluginJSONOutput); checkErr != nil {
			w.failed.Add(1)
			log.Printf("plugin %s event %s output invalid: %v", entry.ID, event.Type, checkErr)
			w.app.notePluginError(entry.ID, "事件处理器返回无效数据")
			continue
		}
		w.delivered.Add(1)
	}
}
