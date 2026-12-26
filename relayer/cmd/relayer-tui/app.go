package main

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CreditsCommunity/bridge/relayer/internal/console"
	"github.com/CreditsCommunity/bridge/relayer/internal/control"
)

type options struct {
	now      func() time.Time
	tick     func() tea.Cmd
	typedDir string
}

type tickMsg struct{}

type app struct{}

func newApp(control.API, options) *app { return &app{} }

func (a *app) Init() tea.Cmd                       { return nil }
func (a *app) Update(tea.Msg) (tea.Model, tea.Cmd) { return a, nil }
func (a *app) View() string                        { return "" }

func operations() []console.Form { return nil }
