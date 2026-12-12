package core

import (
	"encoding/json"
	"errors"
	"os"
	"slices"

	"blackbird/internal/storage"
)

type Settings struct {
	AutoSystemProxy bool           `json:"auto_system_proxy"`
	Subscriptions   []Subscription `json:"subscriptions"`
	Selected        string         `json:"selected_node"`
	Mode            ProxyMode      `json:"mode"`
	Rules           RuleSet        `json:"rules"`
}

func (s Settings) Current() Node {
	for _, sub := range s.Subscriptions {
		for _, n := range sub.Nodes {
			if n.ID == s.Selected && n.Supported() {
				return n
			}
		}
	}
	return Node{}
}

func (s Settings) Upsert(sub Subscription) Settings {
	s.Subscriptions = slices.Clone(s.Subscriptions)
	for i, old := range s.Subscriptions {
		if old.ID == sub.ID {
			s.Subscriptions[i] = sub
			s.Selected = s.Current().ID
			return s
		}
	}
	s.Subscriptions = append(s.Subscriptions, sub)
	return s
}

func (s Settings) Delete(index int) Settings {
	s.Subscriptions = slices.Delete(slices.Clone(s.Subscriptions), index, index+1)
	s.Selected = s.Current().ID
	return s
}

func Load(path string) (Settings, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Settings{Mode: Global}, nil
	}
	if err != nil {
		return Settings{}, err
	}
	var s Settings
	if json.Unmarshal(data, &s) != nil || (s.Mode != Global && s.Mode != Rules && s.Mode != DirectMode) {
		return Settings{}, errors.New("配置文件格式或模式错误")
	}
	for i, r := range s.Rules {
		parsed, err := ParseRule(r.String())
		if err != nil {
			return Settings{}, err
		}
		s.Rules[i] = parsed
	}
	s.Selected = s.Current().ID
	return s, nil
}

// Save replaces the previous snapshot only after the new one is durable.
func (s Settings) Save(path string) error { return storage.SaveJSON(path, s) }
