package skillinstall

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

// findings is what the places held before an install.
type findings struct {
	targets  targetsByPlace   // what earlier installs left
	affected []AffectedTarget // what an install must not touch
	own      []string         // the places with a copy that the user made
}

// survey looks at the places and changes nothing.
func (h history) survey(places map[string]bool, canonical string) findings {
	found := findings{targets: targetsByPlace{}}
	for _, place := range slices.Sorted(maps.Keys(places)) {
		info, err := os.Lstat(place)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		target, recorded := h.at(place, canonical)
		switch {
		case leadsTo(place, canonical):
			// It goes with the canonical place. The user may delete a link that no
			// agent needs, so that one is not recorded.
			if destination, err := os.Readlink(place); err == nil && recorded && places[place] {
				found.targets[place] = linkTarget(place, destination)
			}
		case recorded && target.Kind != targetKindSymlink && err == nil && info.IsDir():
			found.targets[place] = target
			found.compare(place, target.Files)
		case holdsSkill(place):
			found.own = append(found.own, place)
		default:
			found.block(place, AffectedConflicting)
		}
	}
	return found
}

// at returns what an earlier install left at place. Up to 1.4.0 a failed install
// could leave the skill of its version there without recording it (#635).
func (h history) at(place, canonical string) (target Target, recorded bool) {
	if h.receipt.Outcome == OutcomeFailed {
		if files, ok := releasedSkill(place); ok {
			kind := targetKindCopy
			if place == canonical {
				kind = targetKindCanonical
			}
			return Target{Path: place, Kind: kind, Files: files}, true
		}
	}
	target, recorded = h.targets[place]
	return target, recorded
}

// compare blocks place when somebody changed the recorded files there. A file
// that is gone does not count, because an install brings it back.
func (f *findings) compare(place string, files []FileHash) {
	if state := inspectExactTree(place, files); state == targetVerified || state == targetMissing {
		return
	}
	if holdsOnly(place, files) {
		f.block(place, AffectedDrifted)
	} else {
		f.block(place, AffectedConflicting)
	}
}

func (f *findings) block(place string, state AffectedState) {
	advice := "Move " + place + " to another directory, or delete it if you do not need it."
	f.affected = append(f.affected, AffectedTarget{Path: place, State: state, Recovery: []string{advice}})
}

// leadsTo reports whether place is a link to the canonical place, or another
// name of it because a directory above is a link. A link counts also while the
// canonical place is empty.
func leadsTo(place, canonical string) bool {
	if place == canonical {
		return false
	}
	there, placeErr := os.Stat(place)
	skill, err := os.Stat(canonical)
	if placeErr == nil && err == nil {
		return os.SameFile(there, skill)
	}
	destination, err := os.Readlink(place)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(destination) {
		destination = filepath.Join(realPath(filepath.Dir(place)), destination)
	}
	return realPath(destination) == realPath(canonical)
}

// holdsOnly reports whether the directory at root has no file that is not in
// files.
func holdsOnly(root string, files []FileHash) bool {
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if !slices.ContainsFunc(files, func(file FileHash) bool { return joinReceiptPath(root, file.Path) == path }) {
			return errors.New("not recorded")
		}
		return nil
	})
	return err == nil
}

// releasedSkill returns the files that an install by 0.1.0 to 1.4.0 left at
// path. It knows them by their skill file, the only one that changed between
// these versions.
func releasedSkill(path string) (files []FileHash, ok bool) {
	skill, err := hashRegularFile(filepath.Join(path, skillFile))
	if err != nil || !slices.Contains(releasedSkillFiles, skill) {
		return nil, false
	}
	return []FileHash{
		{IdentityFile, hashOf([]byte(IdentityContent))},
		{skillFile, skill},
		{"agents/openai.yaml", "eec1721c5e327e9cb5317d5016e431567f1fc33f12670d9c600e3763ac9c9248"},
	}, true
}

var releasedSkillFiles = []string{
	"19a5fd88bdf025f74a07c11a117024745bc36467a150af2a7c473e0b98a7bb81", // 0.1.0, 0.1.1
	"53f4d2f745271fa3feeaf7a4254ddc4811e853c8b73931b4879960afc12550f0", // 0.2.0
	"15f23ac43ae60738e93cde1878ff7e3a98c2664e780c2cbda8ac44c932fd5f93", // 0.3.0
	"faccd24067312d1bb7cd0bcdb90de239f6eeeec726ac44f7f18fe48770822dc6", // 0.3.1
	"73ff1a90ffd5732c9a08478d27641d4d2294f90ccc0110fd45f3121732d9c34c", // 0.4.0
	"165b22f0274c130d117da04c1e759b5912de3ca1ca5762dfce3ee1d3dee326e4", // 0.5.0
	"232c54660ef1f2e12aeffe71ca0bf761b8503d3c103c3b7c287c379b101eb60c", // 0.6.0 to 0.7.1
	"230e39e7395a54795a9295cbdb7ee4d220d7031e2f786f432050aa89ea43e278", // 0.7.2
	"41033dd6cc6886a85989336a34a92de4d72111267331ab72bff61c66090cb39b", // 0.8.0
	"cf589924d5750c31c8c1901fe46a1431332412ad96b42feb29fe0988dcdbe46b", // 0.9.0
	"5cebda448976cb956335bc8b5a20b1a7e26b16a85b738ed7357830b470e0841f", // 0.9.1
	"23531c90c3b7efbc085fa651d8abdf916b6a5208eae3b752521f7c76ad9d2504", // 0.10.0, 0.10.1
	"96ac13436b0c13a2b19bbb01ffdfd9ffb4bd92efebdabcfedd524a397a0cab00", // 0.11.0
	"608b2c8837f34d1c6e8ab37629004e9677c077e1969277fba2ec8de24088be14", // 0.12.0, 0.12.1
	"4b16c4718f142bf7da1fef798dd1bcdbff13e68dea6e75d74bae801bf49701b3", // 0.13.0
	"f3e46d1fd3caee3381d6ad4c70ed4d42e63fea7e624a5637b75452b9e609afff", // 1.0.0, 1.1.0
	"2a592c14fe0d30e74fb16e5f3488cd2f4d966d7c1e81a6e889a17fe290f1986e", // 1.2.0
	"da5f922880856df321f513e595fb3aa1be333c2b32fbc1ac34a3b112c3a47587", // 1.2.1, 1.3.0
	"793b09a70ce97d157252b36212bbef0b0ead5971540c57eaf50878ee3c65bef2", // 1.3.1
	"b1b6803de986c0943084d12d434959c70936102fcb367ebe2393f606cbe75709", // 1.3.2, 1.4.0
}
