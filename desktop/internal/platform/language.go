package platform

import "strings"

// Native dialogs can appear before a WebView is available. Preserve the
// original cause so service names, OS errors and file paths can be copied.
func ShowOperationError(language, instruction string, cause error) {
	detail := cause.Error()
	if language == "en" {
		detail = instruction + "\n\n" + detail
	}
	ShowErrorMessage("HypoMux", detail)
}

// Windows orders UI languages by preference. A secondary Chinese language
// should not override a non-Chinese primary display language.
func displayLanguage(tags []string) string {
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		base, _, _ := strings.Cut(strings.ReplaceAll(tag, "_", "-"), "-")
		if strings.EqualFold(base, "zh") {
			return "zh"
		}
		return "en"
	}
	return ""
}
