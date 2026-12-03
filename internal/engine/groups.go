package engine

type FunctionGroup struct {
	Name      string
	Functions []Function
}

// FunctionGroups 以组首次出现的位置排序；组内保持 YAML 声明顺序。
func (r Rule) FunctionGroups() []FunctionGroup {
	indexes := make(map[string]int)
	var groups []FunctionGroup
	for _, f := range r.Functions {
		i, ok := indexes[f.Group]
		if !ok {
			i = len(groups)
			indexes[f.Group] = i
			groups = append(groups, FunctionGroup{Name: f.Group})
		}
		groups[i].Functions = append(groups[i].Functions, f)
	}
	return groups
}
