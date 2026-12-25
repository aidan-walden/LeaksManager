package metadata

import (
	"errors"
	"os"
	"slices"
	"strings"

	"go.senan.xyz/taglib"
)

// aboutTheAudio lists the tags that describe a file's audio and not the song.
var aboutTheAudio = []string{"REPLAYGAIN_", "R128_", "ITUNSMPB", "ITUNNORM", "ENCODER", "ENCODEDBY", "ENCODING", "LENGTH", "ACOUSTID_FINGERPRINT", "MP3GAIN_"}

// Transfer makes the file at path carry the tags and the artwork of another file of the same
// song, instead of its own, and then writes tags like Write. The other file can be in any
// format, and if it can't be read, only tags count.
func Transfer(path, from string, tags Tags) error {
	if err := transfer(path, from, tags); err != nil {
		return err
	}
	if err := Write(path, tags); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func transfer(path, from string, tags Tags) (err error) {
	defer recoverTagLib(&err)
	props, err := readProperties(path)
	if err != nil {
		return err
	}
	kept, err := taglib.ReadTags(from)
	if err != nil {
		kept = map[string][]string{}
	}
	for key := range kept {
		name := strings.ToUpper(strings.NewReplacer(" ", "", ":", "").Replace(key))
		if slices.ContainsFunc(aboutTheAudio, func(prefix string) bool { return strings.Contains(name, prefix) }) {
			delete(kept, key)
		}
	}
	if tags.Producers != "" { // The formats keep them under different names.
		delete(kept, taglib.Composer)
		delete(kept, taglib.Producer)
	}
	if err := taglib.WriteTags(path, kept, taglib.Clear); err != nil {
		return err
	}
	for i := range slices.Backward(props.Images) {
		if err := taglib.WriteImageOptions(path, nil, i, "", "", ""); err != nil {
			return err
		}
	}
	if old, err := taglib.ReadProperties(from); err == nil && tags.Cover == nil && len(old.Images) > 0 {
		image, err := taglib.ReadImage(from)
		if err != nil {
			return errors.Join(errors.New("read the artwork"), err)
		}
		return taglib.WriteImageOptions(path, image, 0, frontCover, "", imageMIME(image, old.Images[0].MIMEType))
	}
	return nil
}
