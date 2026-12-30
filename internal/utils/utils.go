package utils

import (
	"fmt"
	"github.com/google/uuid"
	"github.com/schollz/progressbar/v3"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"
)

func FindInSlice(list interface{}, match interface{}) (interface{}, bool) {
	return findInSlice(list, match, false)
}

func FindInSliceFold(list []string, match string) (string, bool) {
	s, o := findInSlice(list, match, true)

	if !o {
		s = ""
	}

	return s.(string), o
}

func findInSlice(list interface{}, match interface{}, stringFold bool) (interface{}, bool) {
	switch list.(type) {
	case []string:
		for _, item := range list.([]string) {
			if stringFold {
				// Check for fold match if folding
				if strings.EqualFold(item, match.(string)) {
					return item, true
				}
			} else {
				// Check for exact match if no folding
				if item == match.(string) {
					return item, true
				}
			}
		}
		return nil, false
	default:
		fmt.Println("FindInSlice: unknown type")
	}
	return nil, false
}

// MergeSlices merges multiple slices and removes duplicates.
func MergeSlices[K comparable](slices ...[]K) []K {
	// Create a map to keep track of unique elements
	uniqueElements := make(map[K]struct{})

	// Iterate over each slice
	for _, slice := range slices {
		for _, value := range slice {
			uniqueElements[value] = struct{}{}
		}
	}

	// Convert map keys to a slice
	var result []K
	for key := range uniqueElements {
		result = append(result, key)
	}

	return result
}

// PadString left-pads the integer part of s with zeros, keeping everything after the first dot.
func PadString(s string, length int) string {
	whole, rest, hasRest := strings.Cut(s, ".")

	if n := utf8.RuneCountInString(whole); n < length {
		whole = strings.Repeat("0", length-n) + whole
	}
	if hasRest {
		return whole + "." + rest
	}
	return whole
}

var leadingNumRe = regexp.MustCompile(`^\d+(?:\.\d+)?`)

// ChapterSortNum turns a chapter number into a sortable float. Sources publish odd
// numbers ("69.69.69", "12a"); those sort by their leading number, else 0.
func ChapterSortNum(num string) float64 {
	f, err := strconv.ParseFloat(num, 64)
	if err != nil {
		f, _ = strconv.ParseFloat(leadingNumRe.FindString(strings.TrimSpace(num)), 64)
	}
	return f
}

func ExtractDate(dirtyDate string) string {
	re := regexp.MustCompile(`(\d{4})[-_/](\d{2})[-_/](\d{2})(T|$)`)

	result := re.FindAllStringSubmatch(dirtyDate, -1)
	if result == nil {
		return ""
	}

	return fmt.Sprintf("%s-%s-%s", result[0][1], result[0][2], result[0][3])
}

func CreateProgressBar(length, maxRunes int, chapterNum string) *progressbar.ProgressBar {
	if rc := utf8.RuneCountInString(chapterNum); rc < maxRunes {
		chapterNum += strings.Repeat(" ", maxRunes-rc)
	}

	return progressbar.NewOptions(length,
		progressbar.OptionSetDescription(fmt.Sprintf("Chapter %s", chapterNum)),
	)
}

func ExpandHomePath(path string) string {
	if strings.HasPrefix(path, "~/") {
		dirname, _ := os.UserHomeDir()
		return filepath.Join(dirname, path[2:])
	}
	return path
}

func IsRunningInContainer() bool {
	if _, err := os.Stat("/.dockerenv"); err != nil {
		return false
	}
	return true
}

func CreateSigIntHandler(f func()) {
	SIGINT := make(chan os.Signal, 1)
	signal.Notify(SIGINT, os.Interrupt, syscall.SIGINT)
	go func() {
		<-SIGINT
		f()
		os.Exit(1)
	}()
}

func IsValidUUID(u string) bool {
	_, err := uuid.Parse(u)
	return err == nil
}

func IsValidURL(str string) bool {
	u, err := url.ParseRequestURI(str)
	if err != nil {
		return false
	}

	// Check if the scheme and host are present
	if u.Scheme == "" || u.Host == "" {
		return false
	}

	return true
}
