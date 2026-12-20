package reflexive

import (
	"errors"
	"fmt"
	"strings"

	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
)

const (
	contextResourceProfileKey = "resource_profile"
	defaultContextProfile     = "light"
)

// Embedded profiles contain only numeric leaves in the engine configuration.
var contextProfileConfig = func() *orderedJSONValue {
	data, err := loadTemplateBytes("context.resource_profiles.json")
	if err != nil {
		panic(err)
	}
	profiles, err := parseOrderedJSON(data)
	if err != nil {
		panic(fmt.Errorf("parse context resource profiles: %w", err))
	}
	if _, ok := profiles.get(defaultContextProfile); !ok {
		panic("context resource profiles must define light")
	}
	return profiles
}()

var contextProfileNames = func() []string {
	names := make([]string, 0, len(contextProfileConfig.object))
	for _, profile := range contextProfileConfig.object {
		names = append(names, profile.key)
	}
	return names
}()

func contextProfileIndex(profile any) (int, error) {
	if profile == nil {
		profile = defaultContextProfile
	}
	if name, ok := profile.(string); ok {
		for i, candidate := range contextProfileNames {
			if strings.TrimSpace(name) == candidate {
				return i, nil
			}
		}
	}
	return 0, errors.New("resource_profile must be light, standard, or intensive")
}

func applyContextProfile(descriptor *orderedJSONValue, profile int) {
	config := descriptor.objectValue(circulation.KeyBrique).objectValue(configuration.KeyEngineCfg)
	selected, _ := contextProfileConfig.get(contextProfileNames[profile])
	for _, family := range selected.object {
		target := config.objectValue(family.key)
		for _, setting := range family.value.object {
			target.set(setting.key, orderedJSONFromAny(setting.value.toAny()))
		}
	}
}
