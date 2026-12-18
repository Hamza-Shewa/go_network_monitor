// Package traffic describes network use per application.
package traffic

import (
	"strings"
	"time"
)

// AppID identifies an application: its lower-case full path, or one of the
// special IDs below.
type AppID string

const (
	// SystemApp is traffic Windows handles itself, such as file sharing or VPN
	// tunnels run by a driver.
	SystemApp AppID = "system"
	// UnknownApp is traffic of a process that could not be identified.
	UnknownApp AppID = "unknown"
)

type App struct {
	ID   AppID
	Name string
	// Path is the program file. Empty for the special IDs.
	Path string
}

// AppFromPath returns the app for a program file. Windows paths ignore case, so
// two spellings of one path are the same app.
func AppFromPath(path string) App {
	if path == "" {
		return App{ID: UnknownApp, Name: "Unknown"}
	}
	name := path[strings.LastIndexByte(path, '\\')+1:]
	if ext := len(name) - len(".exe"); ext > 0 && strings.EqualFold(name[ext:], ".exe") {
		name = name[:ext]
	}
	return App{ID: AppID(strings.ToLower(path)), Name: name, Path: path}
}

// System is the app for traffic Windows handles itself.
func System() App {
	return App{ID: SystemApp, Name: "Windows system"}
}

// Bytes is an amount of traffic as seen from this machine.
type Bytes struct {
	Received uint64
	Sent     uint64
}

func (b Bytes) Add(other Bytes) Bytes {
	return Bytes{Received: b.Received + other.Received, Sent: b.Sent + other.Sent}
}

func (b Bytes) Total() uint64 { return b.Received + b.Sent }

// Flow is one transfer by one process.
type Flow struct {
	ProcessID uint32
	Bytes
}

// Usage is the traffic of one app over some period.
type Usage struct {
	App App
	Bytes
}

// Point is the traffic during one step of a time series.
type Point struct {
	Start time.Time
	Bytes
}

// Alert records the first time an app used the network.
type Alert struct {
	ID  int64
	App App
	At  time.Time
	// Silent alerts are listed but never pop up: they were found while learning
	// which apps this machine already uses.
	Silent bool
}
