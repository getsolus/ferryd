//
// Copyright © 2017-2019 Solus Project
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

package jobs

import (
	"fmt"
	"strconv"

	log "github.com/sirupsen/logrus"

	"github.com/getsolus/ferryd/src/ferryd/core"
)

var (
	deltasEnabled = false
)

// IndexRepoJobHandler is responsible for indexing repositories and should only
// ever be used in sequential queues.
type IndexRepoJobHandler struct {
	repoID string
	files  bool
}

// NewIndexRepoJob will return a job suitable for adding to the job processor
func NewIndexRepoJob(id string, files bool) *JobEntry {
	return &JobEntry{
		sequential: true,
		Type:       IndexRepo,
		Params:     []string{id, fmt.Sprintf("%t", files)},
	}
}

// NewIndexRepoJobHandler will create a job handler for the input job and ensure it validates
func NewIndexRepoJobHandler(j *JobEntry) (*IndexRepoJobHandler, error) {
	if len(j.Params) < 1 || len(j.Params) > 2 {
		return nil, fmt.Errorf("job has invalid parameters")
	}
	files := false
	if len(j.Params) == 2 {
		var err error
		files, err = strconv.ParseBool(j.Params[1])
		if err != nil {
			return nil, err
		}
	}
	return &IndexRepoJobHandler{
		repoID: j.Params[0],
		files:  files,
	}, nil
}

// Execute will index the given repository if possible
func (j *IndexRepoJobHandler) Execute(_ *Processor, manager *core.Manager) error {
	if err := manager.IndexWithFiles(j.repoID, j.files); err != nil {
		return err
	}
	log.WithFields(log.Fields{"repo": j.repoID, "files": j.files}).Info("Indexed repository")
	return nil
}

// Describe returns a human readable description for this job
func (j *IndexRepoJobHandler) Describe() string {
	if j.files {
		return fmt.Sprintf("Index repository '%s' with files index", j.repoID)
	}
	return fmt.Sprintf("Index repository '%s'", j.repoID)
}
