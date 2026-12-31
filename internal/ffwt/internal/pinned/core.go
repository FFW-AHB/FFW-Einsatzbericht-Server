package pinned

// These are the current and historical Core references returned by Open and List
// on a fresh registry at the pinned app revision (see ../../README.md).
var coreRefs = [...]Ref{
	{"de.ffw.core.einsatz", "1.1.0", "sha256:b0d95403499bb88bae21bbbbfa2591401abcf60cd2a0f640f1b9660d6260297a"},
	{"de.ffw.core.sicherheitswache", "1.1.0", "sha256:6ff9eb2acadef53bcd05688b4a776a7c076cf886485a00366df8aa3c812471c6"},
	{"de.ffw.core.uebung", "1.1.0", "sha256:6a0fa54f1f689b23a297e2136bb8225b4c96c14949ed5143907d4f90e35907b8"},
	{"de.ffw.core.einsatz", "1.0.0", "sha256:e331fb99e3b5355596615a14388b5238b0c2fb6f946cfa15431e612fb1f10d37"},
	{"de.ffw.core.sicherheitswache", "1.0.0", "sha256:58d605d581d137998aff554135aab434b126588ab0713ece0468bae1cc5d5457"},
	{"de.ffw.core.uebung", "1.0.0", "sha256:c495213b69a88126dd1124296e9c01598a6c2df0bfbd25a8dcfb76562362235d"},
}

func resolveCoreVersion(id, version string) *Ref {
	for i := range coreRefs {
		if coreRefs[i].ID == id && coreRefs[i].Version == version {
			return &coreRefs[i]
		}
	}
	return nil
}
