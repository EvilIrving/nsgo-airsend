package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// publishRule describes how to find the editor fields of one target app.
// Rules live in <DataDir>/publish-rules.json so a layout change is a file edit.
type publishRule struct {
	TitleHints []string `json:"titleHints,omitempty"`
	BodyHints  []string `json:"bodyHints,omitempty"`
	TitleIDs   []string `json:"titleIds,omitempty"`
	BodyIDs    []string `json:"bodyIds,omitempty"`
	StopBefore []string `json:"stopBefore,omitempty"`
}

var defaultPublishRules = map[string]publishRule{
	"xhs": {
		TitleHints: []string{"填写标题", "添加标题", "输入标题", "标题"},
		BodyHints:  []string{"添加正文", "输入正文", "说点什么", "正文"},
		StopBefore: []string{"发布笔记", "发布"},
	},
	"douyin": {
		TitleHints: []string{"添加标题", "作品标题", "输入标题"},
		BodyHints:  []string{"添加作品描述", "添加正文", "输入描述"},
		StopBefore: []string{"发布"},
	},
}

func (a *airApp) publishRulesPath() string {
	return filepath.Join(a.cx.DataDir(), "publish-rules.json")
}

// loadPublishRules reads the rule file, writing the defaults when it is absent
// or unreadable so the user has a file to edit.
func (a *airApp) loadPublishRules() map[string]publishRule {
	rules := map[string]publishRule{}
	if path := a.publishRulesPath(); path != "" {
		if raw, err := os.ReadFile(path); err == nil {
			if json.Unmarshal(raw, &rules) == nil && len(rules) > 0 {
				return rules
			}
		}
	}
	for k, v := range defaultPublishRules {
		rules[k] = v
	}
	if path := a.publishRulesPath(); path != "" {
		if b, err := json.MarshalIndent(rules, "", "  "); err == nil {
			_ = os.WriteFile(path, append(b, '\n'), 0o644)
		}
	}
	return rules
}

func (a *airApp) publishRuleFor(target string) publishRule {
	if a.publishRules != nil {
		if r, ok := a.publishRules[target]; ok {
			return r
		}
	}
	return defaultPublishRules[target]
}

// initPublishRules loads rules from disk, creating the default file.
func (a *airApp) initPublishRules() {
	a.publishRules = a.loadPublishRules()
}
