package tracker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Project 3 belongs to the organization that owns the configured repository.
// Never use an item from another repository, even when its issue number matches.
const projectNumber = 3

var BoardColumns = []string{"backlog", "ready", "in_progress", "in_review", "done"}

type ProjectStatus struct {
	Status string
	At     time.Time
}

func projectKey(name string) string {
	key := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(name)), " ", "_")
	if !slices.Contains(BoardColumns, key) {
		return ""
	}
	return key
}

type projectItem struct {
	ID      string
	Content struct {
		Number     int32
		Repository struct{ NameWithOwner string }
	}
	Value *struct {
		Name      string
		UpdatedAt time.Time
	}
}

type projectPage struct {
	ID    string
	Field struct {
		ID      string
		Options []struct{ ID, Name string }
	}
	Items struct {
		Nodes    []projectItem
		PageInfo struct {
			HasNextPage bool
			EndCursor   string
		}
	}
}

type projectSnapshot struct {
	id, field string
	options   map[string]string
	items     map[int32]projectItem
}

func (c *GitHubAppClient) graphql(ctx context.Context, query string, vars map[string]any, dst any) error {
	var envelope struct {
		Data   json.RawMessage
		Errors []struct{ Message string }
	}
	_, _, err := c.doJSON(ctx, http.MethodPost, c.apiBase+"/graphql", map[string]any{"query": query, "variables": vars}, &envelope)
	if err != nil {
		return err
	}
	if len(envelope.Errors) > 0 {
		return fmt.Errorf("github project: %s", envelope.Errors[0].Message)
	}
	if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return errors.New("github project: missing response data")
	}
	return json.Unmarshal(envelope.Data, dst)
}

const projectQuery = `query TrackerProject($owner:String!, $number:Int!, $cursor:String) {
 organization(login:$owner) {
  projectV2(number:$number) {
   id
   field(name:"Status"){ ... on ProjectV2SingleSelectField {id options{id name}} }
   items(first:100, after:$cursor) {
    pageInfo {hasNextPage endCursor}
    nodes {
     id
     content { ... on Issue {number repository{nameWithOwner}} }
     value:fieldValueByName(name:"Status"){ ... on ProjectV2ItemFieldSingleSelectValue {name updatedAt} }
    }
   }
  }
 }
}`

func (c *GitHubAppClient) readProject(ctx context.Context) (*projectSnapshot, error) {
	owner, _, _ := strings.Cut(c.repo, "/")
	vars := map[string]any{"owner": owner, "number": projectNumber}
	p := &projectSnapshot{options: map[string]string{}, items: map[int32]projectItem{}}
	for {
		var data struct {
			Organization struct{ ProjectV2 projectPage }
		}
		if err := c.graphql(ctx, projectQuery, vars, &data); err != nil {
			return nil, err
		}
		page := data.Organization.ProjectV2
		if page.ID == "" || page.Field.ID == "" {
			return nil, errors.New("github: project 3 or its Status field is inaccessible")
		}
		if p.id != "" && (page.ID != p.id || page.Field.ID != p.field) {
			return nil, errors.New("github: project changed while reading")
		}
		p.id, p.field = page.ID, page.Field.ID
		for _, o := range page.Field.Options {
			if key := projectKey(o.Name); key != "" {
				p.options[key] = o.ID
			}
		}
		for _, key := range BoardColumns {
			if p.options[key] == "" {
				return nil, fmt.Errorf("github: missing project status %s", key)
			}
		}
		for _, it := range page.Items.Nodes {
			if it.Content.Number <= 0 || !strings.EqualFold(it.Content.Repository.NameWithOwner, c.repo) {
				continue
			}
			if it.ID == "" || (it.Value != nil && projectKey(it.Value.Name) == "") {
				return nil, fmt.Errorf("github: invalid project item for issue %d", it.Content.Number)
			}
			p.items[it.Content.Number] = it
		}
		info := page.Items.PageInfo
		if !info.HasNextPage {
			return p, nil
		}
		if info.EndCursor == "" || vars["cursor"] == info.EndCursor {
			return nil, errors.New("github: invalid project cursor")
		}
		vars["cursor"] = info.EndCursor
	}
}

func (item projectItem) status() ProjectStatus {
	if item.Value == nil {
		return ProjectStatus{}
	}
	return ProjectStatus{Status: projectKey(item.Value.Name), At: item.Value.UpdatedAt}
}

const projectIssueQuery = `query TrackerIssue($owner:String!, $repo:String!, $number:Int!) {
 repository(owner:$owner,name:$repo){issue(number:$number){id}}
}`
const addProjectItem = `mutation TrackerAdd($project:ID!, $issue:ID!) {
 addProjectV2ItemById(input:{projectId:$project,contentId:$issue}){item{id}}
}`
const updateProjectStatus = `mutation TrackerStatus($project:ID!, $item:ID!, $field:ID!, $option:String!) {
 updateProjectV2ItemFieldValue(input:{projectId:$project,itemId:$item,fieldId:$field,value:{singleSelectOptionId:$option}}) {
  projectV2Item{id value:fieldValueByName(name:"Status"){... on ProjectV2ItemFieldSingleSelectValue{name}}}
 }
}`

// SetProjectStatus adds a missing project item only for an explicit write.
// An issue's open/closed state, labels and other projects are independent.
func (c *GitHubAppClient) SetProjectStatus(ctx context.Context, number int32, expected, status string) error {
	if !slices.Contains(BoardColumns, status) || number < 1 {
		return errors.New("github: invalid project status or issue")
	}
	p, err := c.readProject(ctx)
	if err != nil {
		return err
	}
	item := p.items[number]
	if current := item.status().Status; current == status {
		return nil
	} else if expected != "" && current != "" && current != expected {
		return fmt.Errorf("github: status changed to %s, sync first", current)
	}
	if item.ID == "" {
		owner, repo, _ := strings.Cut(c.repo, "/")
		var data struct {
			Repository struct{ Issue struct{ ID string } }
		}
		if err := c.graphql(ctx, projectIssueQuery, map[string]any{"owner": owner, "repo": repo, "number": number}, &data); err != nil {
			return err
		}
		if data.Repository.Issue.ID == "" {
			return errors.New("github: issue is inaccessible")
		}
		var added struct{ AddProjectV2ItemById struct{ Item projectItem } }
		if err := c.graphql(ctx, addProjectItem, map[string]any{"project": p.id, "issue": data.Repository.Issue.ID}, &added); err != nil {
			return err
		}
		item = added.AddProjectV2ItemById.Item
		if item.ID == "" {
			return errors.New("github: missing new project item")
		}
	}
	var updated struct {
		UpdateProjectV2ItemFieldValue struct{ ProjectV2Item projectItem }
	}
	vars := map[string]any{"project": p.id, "field": p.field, "item": item.ID, "option": p.options[status]}
	if err := c.graphql(ctx, updateProjectStatus, vars, &updated); err != nil {
		return err
	}
	got := updated.UpdateProjectV2ItemFieldValue.ProjectV2Item
	if got.ID != item.ID || got.status().Status != status {
		return errors.New("github: did not confirm the project status")
	}
	return nil
}

// Re-read a signed notification so delayed deliveries use the current field value.
const projectItemQuery = `query TrackerItem($id:ID!) {
 node(id:$id){ ... on ProjectV2Item {
   project {number owner{ ... on Organization { login } }}
   content { ... on Issue { number repository{nameWithOwner} } }
   value:fieldValueByName(name:"Status"){ ... on ProjectV2ItemFieldSingleSelectValue{name updatedAt} }
 } }
}`

func (c *GitHubAppClient) ProjectItem(ctx context.Context, id string) (int32, ProjectStatus, error) {
	var data struct {
		Node struct {
			projectItem
			Project struct {
				Number int
				Owner  struct{ Login string }
			}
		}
	}
	if err := c.graphql(ctx, projectItemQuery, map[string]any{"id": id}, &data); err != nil {
		return 0, ProjectStatus{}, err
	}
	item := data.Node
	owner, _, _ := strings.Cut(c.repo, "/")
	if item.Project.Number != projectNumber || !strings.EqualFold(item.Project.Owner.Login, owner) || !strings.EqualFold(item.Content.Repository.NameWithOwner, c.repo) {
		return 0, ProjectStatus{}, nil
	}
	return item.Content.Number, item.status(), nil
}
