package skills

import "fmt"

var topics = map[string]string{
	"process-manager": processManager,
	"logger":          "",
	"profiler":        "",
	"debugger":        debugger,
}

var loggerSkills = map[string]string{
	"go":         loggerGo,
	"python":     loggerPython,
	"typescript": loggerTypeScript,
}

var profilerSkills = map[string]string{
	"go":         profilerGo,
	"python":     profilerPython,
	"typescript": profilerTypeScript,
}

func Lookup(topic, lang string) (string, error) {
	if topic == "" {
		return overview, nil
	}

	switch topic {
	case "logger":
		if lang == "" {
			lang = "go"
		}
		doc, ok := loggerSkills[lang]
		if !ok {
			return "", fmt.Errorf("no logger skill for language %q (available: go, python, typescript)", lang)
		}
		return doc, nil

	case "profiler":
		if lang == "" {
			lang = "go"
		}
		doc, ok := profilerSkills[lang]
		if !ok {
			return "", fmt.Errorf("no profiler skill for language %q (available: go, python, typescript)", lang)
		}
		return doc, nil

	default:
		doc, ok := topics[topic]
		if !ok || doc == "" {
			return "", fmt.Errorf("unknown skill %q (available: process-manager, logger, profiler, debugger)", topic)
		}
		return doc, nil
	}
}
