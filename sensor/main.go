// Command box-sensor turns Tetragon's kernel events into one record per outbound connection.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"time"
)

type settings struct {
	events      string
	metrics     string
	hub         string
	node        string
	boxBinary   string
	reportEvery time.Duration
	healthEvery time.Duration
}

// The Docker build sets version with the linker's -X flag.
var version string

func sensorVersion(version string, info *debug.BuildInfo) string {
	if version != "" {
		return version
	}
	if info == nil {
		return "devel"
	}
	for _, setting := range info.Settings {
		if setting.Key == "vcs.revision" && setting.Value != "" {
			return setting.Value + " (" + info.GoVersion + ")"
		}
	}
	return "devel (" + info.GoVersion + ")"
}

func main() {
	var s settings
	showVersion := flag.Bool("version", false, "print the sensor version and exit")
	flag.StringVar(&s.events, "events", "/var/log/tetragon/tetragon.log", "Tetragon's JSON event file")
	flag.StringVar(&s.metrics, "tetragon-metrics", "http://127.0.0.1:2112/metrics", "Tetragon's metrics address")
	flag.StringVar(&s.hub, "hub", "", "base address of an OTLP receiver, for example http://hub:4318 (default: JSON lines on stdout)")
	flag.StringVar(&s.node, "node", os.Getenv("NODE_NAME"), "name of this node")
	flag.StringVar(&s.boxBinary, "box-binary", "/opt/box/box", "path of the Box program inside its container")
	flag.DurationVar(&s.reportEvery, "report-every", 10*time.Second, "time between updates of an open connection")
	flag.DurationVar(&s.healthEvery, "health-every", 30*time.Second, "time between health records")
	flag.Parse()
	if *showVersion {
		info, _ := debug.ReadBuildInfo()
		fmt.Println(sensorVersion(version, info))
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	send := toLines(os.Stdout, s.node)
	if s.hub != "" {
		send = toHub(&http.Client{}, strings.TrimRight(s.hub, "/"), s.node)
	}
	run(ctx, s, send)
}

// retryHealthEvery is short, because the hub trusts no denial while a sensor is faulty.
const retryHealthEvery = 5 * time.Second

func run(ctx context.Context, s settings, send sink) {
	exporter := NewExporter(send, time.Second, 30*time.Second, func(err error) { log.Printf("export: %v", err) })
	exporting, stopExporting := context.WithCancel(context.Background())
	var exports sync.WaitGroup
	exports.Go(func() { exporter.Run(exporting) })
	defer func() {
		stopExporting()
		exports.Wait()
	}()

	var file fileStatus
	lines := make(chan []byte, 1024)
	go follow(ctx, s.events, lines, file.set)

	tracker := NewTracker(s.node, s.boxBinary, s.reportEvery)
	var health, reported Health
	report := time.NewTicker(500 * time.Millisecond)
	defer report.Stop()
	checkup := time.NewTimer(time.Second)
	defer checkup.Stop()
	for {
		select {
		case line := <-lines:
			health.EventsRead++
			event, err := parseEvent(line)
			if err != nil {
				health.EventsUnreadable++
				continue
			}
			tracker.Add(event, time.Now())
		case now := <-report.C:
			exportConnections(exporter, tracker.Report(now))
		case <-checkup.C:
			metrics, metricsError := readTetragonMetrics(ctx, s.metrics)
			health.At = time.Now()
			if metricsError == nil {
				health.EventsLost = metrics.lost
			}
			health.ConnectionsOpen, health.ConnectionsUnseen = tracker.Open(), tracker.Unseen
			health.RecordsDropped = exporter.Dropped() + tracker.Untracked
			health.Problems = diagnose(reported, health, file.get(), metricsError, metrics)
			health.Healthy = len(health.Problems) == 0
			reported = health
			exporter.Add(Record{Health: new(health)})
			next := s.healthEvery
			if !health.Healthy {
				next = min(next, retryHealthEvery)
			}
			checkup.Reset(next)
		case <-ctx.Done():
			exportConnections(exporter, tracker.Report(time.Now().Add(s.reportEvery)))
			return
		}
	}
}

func exportConnections(exporter *Exporter, connections []Connection) {
	records := make([]Record, len(connections))
	for i := range connections {
		records[i].Connection = &connections[i]
	}
	exporter.Add(records...)
}

type fileStatus struct {
	mu  sync.Mutex
	err error
}

func (f *fileStatus) set(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *fileStatus) get() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.err
}
