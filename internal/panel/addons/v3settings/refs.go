package v3settings

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/store/db"
)

// panelObject is an object of the panel as a form names it (x-mikan-ref): a tariff of the id 3.
type panelObject struct {
	kind string
	id   int64
}

// missingObjects are the problems of the values that name an object of the panel there is not, in the
// order of refs; a chat is one granted to iid. It asks the database once, whatever the number of refs.
func (s *Service) missingObjects(ctx context.Context, iid string, refs []manifest.ObjectRef) ([]Problem, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	named := make(map[panelObject]bool, len(refs)) // whether it is missing
	asked := db.ListMissingPanelObjectsParams{Iid: iid}
	for _, ref := range refs {
		object, ok := objectOf(ref)
		if _, met := named[object]; !ok || met {
			continue
		}
		named[object] = false
		asked.Kinds, asked.Ids = append(asked.Kinds, object.kind), append(asked.Ids, object.id)
	}
	missing, err := s.store.Q.ListMissingPanelObjects(ctx, asked)
	if err != nil {
		return nil, fmt.Errorf("v3settings: the objects of the panel a form names: %w", err)
	}
	for _, row := range missing {
		named[panelObject{row.Kind, row.ID}] = true
	}
	var problems []Problem
	for _, ref := range refs {
		if object, ok := objectOf(ref); !ok || named[object] {
			problems = append(problems, Problem{Path: pathOf(ref.Pointer), Code: ProblemNotFound})
		}
	}
	return problems, nil
}

// objectOf is the object ref names; ok is false for a value that is no id, written as ids are.
func objectOf(ref manifest.ObjectRef) (object panelObject, ok bool) {
	var text string
	switch id := ref.ID.(type) {
	case json.Number: // a whole one, as wholeNumbers left it
		text = id.String()
	case string:
		text = id
	}
	id, err := strconv.ParseInt(text, 10, 64)
	return panelObject{kind: ref.Kind, id: id}, err == nil && strconv.FormatInt(id, 10) == text
}
