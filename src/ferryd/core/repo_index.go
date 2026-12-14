//
// Copyright © 2017-2025 Solus Project
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//

package core

import (
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	log "github.com/sirupsen/logrus"

	"github.com/getsolus/ferryd/src/libdb"
	"github.com/getsolus/libeopkg/archive"
	"github.com/getsolus/libeopkg/index"
	"github.com/getsolus/libeopkg/shared"
)

// initDistribution will look for the distribution.xml file which will define
// the all-important Obsoletes set
func (r *Repository) initDistribution() error {
	r.dist = nil

	dpath := filepath.Join(r.assetPath, "distribution.xml")
	if !PathExists(dpath) {
		log.WithFields(log.Fields{
			"repo": r.ID,
		}).Warning("No distribution.xml defined")
		return nil
	}
	dist, err := index.NewDistribution(dpath)
	if err != nil {
		return err
	}
	r.dist = dist
	return nil
}

// emitDistribution is responsible for loading the distribution.xml file from
// the assets store and merging it into the final index
func (r *Repository) emitDistribution(encoder *xml.Encoder) error {
	elem := xml.StartElement{
		Name: xml.Name{
			Local: "Distribution",
		},
	}
	return encoder.EncodeElement(r.dist, elem)
}

// emitComponents is responsible for loading the components.xml file from
// the assets store and merging it into the final index
func (r *Repository) emitComponents(encoder *xml.Encoder) error {
	dpath := filepath.Join(r.assetPath, "components.xml")
	if !PathExists(dpath) {
		log.WithFields(log.Fields{
			"repo": r.ID,
		}).Warning("No components.xml defined")
		return nil
	}
	comp, err := index.NewComponents(dpath)
	if err != nil {
		return err
	}

	elem := xml.StartElement{
		Name: xml.Name{
			Local: "Component",
		},
	}

	for i := range comp.Components {
		c := &comp.Components[i]
		if err := encoder.EncodeElement(c, elem); err != nil {
			return err
		}
	}
	// Now finalise the document
	return nil
}

// emitGroups is responsible for loading the groups.xml file from
// the assets store and merging it into the final index
func (r *Repository) emitGroups(encoder *xml.Encoder) error {
	dpath := filepath.Join(r.assetPath, "groups.xml")
	if !PathExists(dpath) {
		log.WithFields(log.Fields{
			"repo": r.ID,
		}).Warning("No groups.xml defined")
		return nil
	}
	grp, err := index.NewGroups(dpath)
	if err != nil {
		return err
	}

	elem := xml.StartElement{
		Name: xml.Name{
			Local: "Group",
		},
	}

	for i := range grp.Groups {
		g := &grp.Groups[i]
		if err := encoder.EncodeElement(g, elem); err != nil {
			return err
		}
	}
	return nil
}

// indexPackageFromArchive copies the stored package metadata for index
// emission.
func indexPackageFromArchive(pkg *archive.Package) *index.Package {
	indexPkg := *pkg
	indexPkg.DeltaPackages = nil
	indexPkg.Normalize()
	return &indexPkg
}

// pushDeltaPackages will insert all applicable (usable) delta packages from
// our repository into the emitted index
func (r *Repository) pushDeltaPackages(db libdb.Database, pool *Pool, entry *PoolEntry, indexPkg *index.Package) error {
	// Get our local entry
	repoEntry, err := r.GetEntry(db, entry.Meta.Name)
	if err != nil {
		return err
	}

	var deltas []index.Delta

	// Find all delta IDs
	for _, id := range repoEntry.Deltas {
		poolEnt, err := pool.GetEntry(db, id)
		if err != nil {
			return err
		}
		if poolEnt.Delta == nil {
			return fmt.Errorf("invalid delta record, corruption: %s", id)
		}

		// Basically the ToRelease must be for this release
		if poolEnt.Delta.ToRelease != entry.Meta.GetRelease() {
			continue
		}

		// Insert delta and clone the pool entry meta for it
		deltas = append(deltas, index.Delta{
			ReleaseFrom: poolEnt.Delta.FromRelease,
			PackageURI:  poolEnt.Meta.PackageURI,
			PackageSize: poolEnt.Meta.PackageSize,
			PackageHash: poolEnt.Meta.PackageHash,
		})
	}

	// Deltas implicitly sorted by sort.Strings on their IDs
	if len(deltas) > 0 {
		indexPkg.DeltaPackages = &deltas
	}

	return nil
}

func (r *Repository) emitIndexPackage(db libdb.Database, pool *Pool, pkg string, encoder *xml.Encoder, entry *PoolEntry) error {
	// Wrap every output item as Package
	elem := xml.StartElement{
		Name: xml.Name{
			Local: "Package",
		},
	}

	// Retain compatibility with eopkg, auto-drop -dbginfo
	nom := entry.Meta.Name
	if strings.HasSuffix(nom, "-dbginfo") {
		nom = nom[0 : len(nom)-8]
	}

	// Check if its obsolete, if its automatically obsolete through our
	// dbginfo trick, warn in the console
	if r.dist != nil && r.dist.IsObsolete(nom) {
		if nom != entry.Name {
			log.WithFields(log.Fields{
				"repo": r.ID,
				"id":   pkg,
			}).Error("Abandoned obsolete package, please run 'trim obsolete'")
		}
		return nil
	}

	// Warn that a package depends on an obsolete package so that it can be
	// purged from the repo (as it won't work!)
	if entry.Meta.RuntimeDependencies != nil && r.dist != nil {
		for _, p := range *entry.Meta.RuntimeDependencies {
			if r.dist.IsObsolete(p.Name) {
				log.WithFields(log.Fields{
					"repo":       r.ID,
					"package":    entry.Name,
					"dependency": p.Name,
				}).Warning("Encountered uninstallable package depending on obsolete package. Please address")
			}
		}
	}

	indexPkg := indexPackageFromArchive(entry.Meta)

	// Shove in the delta packages now
	if err := r.pushDeltaPackages(db, pool, entry, indexPkg); err != nil {
		return err
	}

	return encoder.EncodeElement(indexPkg, elem)
}

// collectPackageIDs returns the sorted IDs of the published packages which
// should be emitted in the index, skipping any obsolete packages.
func (r *Repository) collectPackageIDs(db libdb.Database) ([]string, error) {
	var pkgIds []string
	rootBucket := db.Bucket([]byte(DatabaseBucketRepo)).Bucket([]byte(r.ID)).Bucket([]byte(DatabaseBucketPackage))

	err := rootBucket.ForEach(func(k, v []byte) error {
		entry := RepoEntry{}
		if err := rootBucket.Decode(v, &entry); err != nil {
			return err
		}

		if r.dist != nil && r.dist.IsObsolete(entry.Name) {
			return nil
		}

		pkgIds = append(pkgIds, entry.Published)
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Ensure we'll emit in a sane order
	sort.Strings(pkgIds)
	return pkgIds, nil
}

// emitIndex does the heavy lifting of writing to the given file descriptor,
// i.e. serialising the DB repo out to the index file
func (r *Repository) emitIndex(db libdb.Database, pool *Pool, file *os.File) error {
	pkgIds, err := r.collectPackageIDs(db)
	if err != nil {
		return err
	}

	encoder := xml.NewEncoder(NewEscapedWriter(file))
	encoder.Indent("    ", "    ")

	// Ensure we have the start element
	if err := encoder.EncodeToken(xml.StartElement{Name: xml.Name{Local: "PISI"}}); err != nil {
		return err
	}

	// Ensure distribution is at the head
	if err := r.emitDistribution(encoder); err != nil {
		return err
	}

	for _, pkg := range pkgIds {
		entry, err := pool.GetEntry(db, pkg)
		if err != nil {
			return err
		}
		if err = r.emitIndexPackage(db, pool, pkg, encoder, entry); err != nil {
			return err
		}
	}

	// Stick in the components
	if err := r.emitComponents(encoder); err != nil {
		return err
	}

	// Stick in the groups ..
	if err := r.emitGroups(encoder); err != nil {
		return err
	}

	// Now finalise the document
	if err := encoder.EncodeToken(xml.EndElement{Name: xml.Name{Local: "PISI"}}); err != nil {
		return err
	}

	return encoder.Flush()
}

// emitFilesIndex writes the optional supplemental index of files provided by
// each published package.
func (r *Repository) emitFilesIndex(db libdb.Database, pool *Pool, file *os.File) error {
	pkgIds, err := r.collectPackageIDs(db)
	if err != nil {
		return err
	}

	type pkgRef struct {
		id      string
		name    string
		version string
		release string
		meta    *archive.Package
	}

	// Gather only the metadata first so the package list can be sorted without
	// holding every package's file list in memory at once.
	refs := make([]pkgRef, 0, len(pkgIds))
	for _, pkgID := range pkgIds {
		entry, err := pool.GetEntry(db, pkgID)
		if err != nil {
			return err
		}

		// Match the main index's handling of -dbginfo packages
		nom := entry.Meta.Name
		if strings.HasSuffix(nom, "-dbginfo") {
			nom = nom[0 : len(nom)-8]
		}
		if r.dist != nil && r.dist.IsObsolete(nom) {
			continue
		}

		refs = append(refs, pkgRef{
			id:      pkgID,
			name:    entry.Meta.Name,
			version: entry.Meta.GetVersion(),
			release: strconv.Itoa(entry.Meta.GetRelease()),
			meta:    entry.Meta,
		})
	}

	sort.Slice(refs, func(i, j int) bool {
		a, b := refs[i], refs[j]
		if a.name != b.name {
			return a.name < b.name
		}
		if a.version != b.version {
			return a.version < b.version
		}
		return a.release < b.release
	})

	encoder := xml.NewEncoder(NewEscapedWriter(file))
	encoder.Indent("    ", "    ")
	if err := encoder.EncodeToken(xml.StartElement{Name: xml.Name{Local: "PISI"}}); err != nil {
		return err
	}
	if err := encoder.EncodeToken(xml.StartElement{Name: xml.Name{Local: "Packages"}}); err != nil {
		return err
	}

	for _, ref := range refs {
		pkgPath := pool.GetMetaPoolPath(ref.id, ref.meta)
		pkgArchive, err := archive.Open(pkgPath)
		if err != nil {
			return fmt.Errorf("open '%s' for files index: %w", ref.id, err)
		}
		if err = pkgArchive.ReadFiles(); err != nil {
			pkgArchive.Close()
			return fmt.Errorf("read files for '%s': %w", ref.id, err)
		}

		files := make([]string, 0, len(pkgArchive.Files.File))
		for _, f := range pkgArchive.Files.File {
			files = append(files, f.Path)
		}
		pkgArchive.Close()
		sort.Strings(files)

		entry := index.PackageFileList{
			Name:    ref.name,
			Version: ref.version,
			Release: ref.release,
			Files:   files,
		}
		if err := encoder.EncodeElement(entry, xml.StartElement{Name: xml.Name{Local: "Package"}}); err != nil {
			return err
		}
	}

	if err := encoder.EncodeToken(xml.EndElement{Name: xml.Name{Local: "Packages"}}); err != nil {
		return err
	}
	if err := encoder.EncodeToken(xml.EndElement{Name: xml.Name{Local: "PISI"}}); err != nil {
		return err
	}
	return encoder.Flush()
}

// writeFilesIndex emits the files index and its checksum and compressed
// artifacts, recording the temporary paths and their final names in mapping.
func (r *Repository) writeFilesIndex(db libdb.Database, pool *Pool, mapping map[string]string) error {
	indexPath := filepath.Join(r.path, "eopkg-files.xml.new")
	indexPathFinal := filepath.Join(r.path, "eopkg-files.xml")
	mapping[indexPath] = indexPathFinal

	f, err := os.Create(indexPath)
	if err != nil {
		return err
	}
	err = r.emitFilesIndex(db, pool, f)
	f.Close()
	if err != nil {
		return err
	}

	indexPathSha := filepath.Join(r.path, "eopkg-files.xml.sha1sum.new")
	indexPathShaFinal := filepath.Join(r.path, "eopkg-files.xml.sha1sum")
	mapping[indexPathSha] = indexPathShaFinal
	if err := WriteSha1sum(indexPath, indexPathSha); err != nil {
		return err
	}

	indexPathSha256 := filepath.Join(r.path, "eopkg-files.xml.sha256sum.new")
	indexPathSha256Final := filepath.Join(r.path, "eopkg-files.xml.sha256sum")
	mapping[indexPathSha256] = indexPathSha256Final
	if err := WriteSha256sum(indexPath, indexPathSha256); err != nil {
		return err
	}

	indexPathXz := filepath.Join(r.path, "eopkg-files.xml.new.xz")
	indexPathXzFinal := filepath.Join(r.path, "eopkg-files.xml.xz")
	mapping[indexPathXz] = indexPathXzFinal
	if err := shared.XzFile(indexPath, true); err != nil {
		return err
	}

	indexPathXzSha := filepath.Join(r.path, "eopkg-files.xml.xz.sha1sum.new")
	indexPathXzShaFinal := filepath.Join(r.path, "eopkg-files.xml.xz.sha1sum")
	mapping[indexPathXzSha] = indexPathXzShaFinal
	if err := WriteSha1sum(indexPathXz, indexPathXzSha); err != nil {
		return err
	}

	indexPathXzSha256 := filepath.Join(r.path, "eopkg-files.xml.xz.sha256sum.new")
	indexPathXzSha256Final := filepath.Join(r.path, "eopkg-files.xml.xz.sha256sum")
	mapping[indexPathXzSha256] = indexPathXzSha256Final
	return WriteSha256sum(indexPathXz, indexPathXzSha256)
}

// Index will attempt to write the eopkg index out to disk
// This only requires a read-only database view
func (r *Repository) Index(db libdb.Database, pool *Pool, files bool) error {
	r.indexMut.Lock()
	defer r.indexMut.Unlock()
	var errAbort error

	if err := r.checkWrite(); err != nil {
		return err
	}

	indexPath := filepath.Join(r.path, "eopkg-index.xml.new")
	indexPathFinal := filepath.Join(r.path, "eopkg-index.xml")
	mapping := make(map[string]string)
	mapping[indexPath] = indexPathFinal

	defer func() {
		if errAbort != nil {
			for k := range mapping {
				log.WithFields(log.Fields{
					"id":    r.ID,
					"path":  k,
					"error": errAbort,
				}).Error("Removing potentially corrupt index file")
				os.Remove(k)
			}
		}
	}()

	if err := r.initDistribution(); err != nil {
		return err
	}

	// Create index file
	f, err := os.Create(indexPath)
	if err != nil {
		errAbort = err
		return errAbort
	}

	// Write the index file
	errAbort = r.emitIndex(db, pool, f)
	f.Close()
	if errAbort != nil {
		return errAbort
	}

	// Sing the theme tune
	indexPathSha := filepath.Join(r.path, "eopkg-index.xml.sha1sum.new")
	indexPathShaFinal := filepath.Join(r.path, "eopkg-index.xml.sha1sum")
	mapping[indexPathSha] = indexPathShaFinal

	// Star in it
	if errAbort = WriteSha1sum(indexPath, indexPathSha); errAbort != nil {
		return errAbort
	}

	// Create a sha256sum file as well
	indexPathSha256 := filepath.Join(r.path, "eopkg-index.xml.sha256sum.new")
	indexPathSha256Final := filepath.Join(r.path, "eopkg-index.xml.sha256sum")
	mapping[indexPathSha256] = indexPathSha256Final

	if errAbort = WriteSha256sum(indexPath, indexPathSha256); errAbort != nil {
		return errAbort
	}

	// Write our XZ index out
	indexPathXz := filepath.Join(r.path, "eopkg-index.xml.new.xz")
	indexPathXzFinal := filepath.Join(r.path, "eopkg-index.xml.xz")
	mapping[indexPathXz] = indexPathXzFinal

	if errAbort = shared.XzFile(indexPath, true); errAbort != nil {
		return errAbort
	}

	// Write sha1sum for our xz file
	indexPathXzSha := filepath.Join(r.path, "eopkg-index.xml.xz.sha1sum.new")
	indexPathXzShaFinal := filepath.Join(r.path, "eopkg-index.xml.xz.sha1sum")
	mapping[indexPathXzSha] = indexPathXzShaFinal

	// xz sha1
	if errAbort = WriteSha1sum(indexPathXz, indexPathXzSha); errAbort != nil {
		return errAbort
	}

	// Write sha256sum for our xz file
	indexPathXzSha256 := filepath.Join(r.path, "eopkg-index.xml.xz.sha256sum.new")
	indexPathXzSha256Final := filepath.Join(r.path, "eopkg-index.xml.xz.sha256sum")
	mapping[indexPathXzSha256] = indexPathXzSha256Final

	// xz sha256
	if errAbort = WriteSha256sum(indexPathXz, indexPathXzSha256); errAbort != nil {
		return errAbort
	}

	// Optionally write the supplemental files index
	if files {
		if errAbort = r.writeFilesIndex(db, pool, mapping); errAbort != nil {
			return errAbort
		}
	}

	for k, v := range mapping {
		if errAbort = os.Rename(k, v); errAbort != nil {
			return errAbort
		}
	}

	errAbort = purgeCloudflare(r.ID)
	if errAbort != nil {
		return errAbort
	}

	return nil
}
