package export

import "fmt"

// SliceUpTo returns the images up to and including upToName, or all of them
// when upToName is empty. Generic over the list type via a name accessor.
func SliceUpTo[T any](all []T, name func(T) string, upToName string) ([]T, error) {
	if upToName == "" {
		return all, nil
	}
	idx := -1
	for i, img := range all {
		if name(img) == upToName {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, fmt.Errorf("%q is no longer in this folder — reopen the project and try again", upToName)
	}
	return all[:idx+1], nil
}
