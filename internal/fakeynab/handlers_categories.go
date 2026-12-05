package fakeynab

import (
	"strings"
	"time"
)

type saveCategory struct {
	CategoryGroupID      opt[string] `json:"category_group_id"`
	GoalFrequency        opt[string] `json:"goal_frequency"`
	GoalNeedsWholeAmount opt[bool]   `json:"goal_needs_whole_amount"`
	GoalTarget           opt[int64]  `json:"goal_target"`
	GoalTargetDate       opt[string] `json:"goal_target_date"`
	Name                 opt[string] `json:"name"`
	Note                 opt[string] `json:"note"`
}

func decodeCategory(body []byte) (saveCategory, *apiError) {
	var wrapper struct {
		Category *saveCategory `json:"category"`
	}
	if err := decodeBody(body, &wrapper); err != nil {
		return saveCategory{}, err
	}
	if wrapper.Category == nil {
		return saveCategory{}, badRequest("category is required")
	}
	return *wrapper.Category, nil
}

func (c *call) writableGroup(id string) (*group, *apiError) {
	g := c.plan.group(id)
	if g == nil {
		return nil, badRequest("category_group_id %s does not exist", id)
	}
	if g.internal {
		return nil, badRequest("Categories cannot be placed in the internal group %s", g.name)
	}
	return g, nil
}

func createCategory(c *call) (response, *apiError) {
	in, err := decodeCategory(c.body)
	if err != nil {
		return response{}, err
	}
	if !in.Name.has() || strings.TrimSpace(in.Name.v) == "" {
		return response{}, badRequest("category.name is required")
	}
	if !in.CategoryGroupID.has() {
		return response{}, badRequest("category.category_group_id is required")
	}
	g, err := c.writableGroup(in.CategoryGroupID.v)
	if err != nil {
		return response{}, err
	}
	cat := &category{id: c.s.st.newID(kindCategory), name: in.Name.v, note: nonEmpty(in.Note)}
	if err := applyTarget(cat, in, c.s.st.now); err != nil {
		return response{}, err
	}
	g.categories = append(g.categories, cat)
	return created(func() any { return c.savedCategory(cat, g) }), nil
}

func updateCategory(c *call) (response, *apiError) {
	cat, g, err := c.category()
	if err != nil {
		return response{}, err
	}
	in, err := decodeCategory(c.body)
	if err != nil {
		return response{}, err
	}
	if cat.internal {
		return response{}, badRequest("The internal category %s cannot be changed", cat.name)
	}
	if in.Name.set {
		if !in.Name.has() || strings.TrimSpace(in.Name.v) == "" {
			return response{}, badRequest("category.name cannot be empty")
		}
		cat.name = in.Name.v
	}
	if in.Note.set {
		cat.note = nonEmpty(in.Note)
	}
	if in.CategoryGroupID.has() && in.CategoryGroupID.v != g.id {
		if cat.creditCardAccountID != "" {
			return response{}, badRequest("A credit card payment category cannot change groups")
		}
		next, err := c.writableGroup(in.CategoryGroupID.v)
		if err != nil {
			return response{}, err
		}
		removeCategory(g, cat)
		next.categories = append(next.categories, cat)
		g = next
	}
	if err := applyTarget(cat, in, c.s.st.now); err != nil {
		return response{}, err
	}
	return ok(func() any { return c.savedCategory(cat, g) }), nil
}

func (c *call) savedCategory(cat *category, g *group) any {
	v := c.fresh()
	return map[string]any{"category": v.category(cat, g, v.currentMonth()), "server_knowledge": c.knowledge()}
}

func nonEmpty(field opt[string]) *string {
	if !field.has() || field.v == "" {
		return nil
	}
	return ptr(field.v)
}

var goalCadences = map[string]int{"monthly": 1, "weekly": 2, "yearly": 13}

// applyTarget applies the goal_* fields of a category save as the spec
// describes them: goal_frequency replaces the target with a recurring
// NEED target; goal_target creates a monthly NEED target (MF on a credit
// card payment category) or changes the amount, and null or 0 removes
// it; goal_target_date and goal_needs_whole_amount adjust an existing
// target.
func applyTarget(cat *category, in saveCategory, now time.Time) *apiError {
	creation := monthOfTime(now.UTC())
	if in.GoalTarget.has() && in.GoalTarget.v < 0 {
		return badRequest("goal_target must not be negative")
	}
	var date *string
	if in.GoalTargetDate.has() {
		if _, err := parseDate("goal_target_date", in.GoalTargetDate.v); err != nil {
			return err
		}
		date = ptr(in.GoalTargetDate.v)
	}

	if in.GoalFrequency.set {
		cadence, known := goalCadences[in.GoalFrequency.v]
		if !known {
			return badRequest("goal_frequency must be one of monthly, weekly, yearly")
		}
		if cat.creditCardAccountID != "" {
			return badRequest("goal_frequency is not supported for credit card payment categories")
		}
		amount := in.GoalTarget.v
		if !in.GoalTarget.has() {
			if cat.target == nil {
				return badRequest("goal_frequency requires goal_target")
			}
			amount = cat.target.amount
		}
		if amount == 0 {
			return badRequest("goal_frequency requires a positive goal_target")
		}
		if cadence == 2 && date != nil {
			return badRequest("A weekly target cannot have goal_target_date")
		}
		if cadence == 13 && date == nil {
			return badRequest("A yearly target requires goal_target_date")
		}
		needsWhole := true
		if cat.target != nil && cat.target.needsWhole != nil {
			needsWhole = *cat.target.needsWhole
		}
		if in.GoalNeedsWholeAmount.has() {
			needsWhole = in.GoalNeedsWholeAmount.v
		}
		t := &target{typ: "NEED", amount: amount, cadence: ptr(cadence), cadenceFreq: ptr(1), creationMonth: creation, date: date, needsWhole: ptr(needsWhole)}
		if cadence == 2 {
			t.day = ptr(int(now.UTC().Weekday()))
		}
		cat.target = t
		return nil
	}

	if in.GoalTarget.set {
		if !in.GoalTarget.has() || in.GoalTarget.v == 0 {
			cat.target = nil
			return nil
		}
		if cat.target == nil {
			t := &target{typ: "NEED", amount: in.GoalTarget.v, cadence: ptr(1), cadenceFreq: ptr(1), creationMonth: creation, needsWhole: ptr(true)}
			if cat.creditCardAccountID != "" {
				t.typ, t.needsWhole = "MF", nil
			}
			cat.target = t
		} else {
			cat.target.amount = in.GoalTarget.v
		}
	}
	if in.GoalTargetDate.set {
		if cat.target == nil {
			return badRequest("goal_target_date requires a target; send goal_target too")
		}
		if date == nil && cadenceOf(cat.target) == 13 {
			return badRequest("A yearly target requires goal_target_date")
		}
		cat.target.date = date
	}
	if in.GoalNeedsWholeAmount.set {
		if cat.target == nil || cat.target.typ != "NEED" {
			return badRequest("goal_needs_whole_amount is only supported for NEED targets")
		}
		cat.target.needsWhole = in.GoalNeedsWholeAmount.pointer()
	}
	return nil
}

func decodeGroupName(body []byte) (string, *apiError) {
	var wrapper struct {
		Group *struct {
			Name opt[string] `json:"name"`
		} `json:"category_group"`
	}
	if err := decodeBody(body, &wrapper); err != nil {
		return "", err
	}
	if wrapper.Group == nil {
		return "", badRequest("category_group is required")
	}
	name := wrapper.Group.Name.v
	if strings.TrimSpace(name) == "" {
		return "", badRequest("category_group.name is required")
	}
	if len([]rune(name)) > 50 {
		return "", badRequest("category_group.name must be at most 50 characters")
	}
	return name, nil
}

func createCategoryGroup(c *call) (response, *apiError) {
	name, err := decodeGroupName(c.body)
	if err != nil {
		return response{}, err
	}
	g := &group{id: c.s.st.newID(kindGroup), name: name}
	c.plan.groups = append(c.plan.groups, g)
	return created(func() any {
		return map[string]any{"category_group": c.fresh().group(g), "server_knowledge": c.knowledge()}
	}), nil
}

func updateCategoryGroup(c *call) (response, *apiError) {
	id := c.params["category_group_id"]
	g := c.plan.group(id)
	if g == nil {
		return response{}, resourceNotFound("Category group %s not found", id)
	}
	name, err := decodeGroupName(c.body)
	if err != nil {
		return response{}, err
	}
	if g.internal {
		return response{}, badRequest("The internal group %s cannot be renamed", g.name)
	}
	g.name = name
	return ok(func() any {
		return map[string]any{"category_group": c.fresh().group(g), "server_knowledge": c.knowledge()}
	}), nil
}
