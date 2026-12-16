package tools

// dedupeIDs returns ids with later repeats removed, keeping the order of first
// occurrences. The result is never nil, so an explicit empty list still reaches
// Centreon as [].
//
// Centreon's PATCH of a host's templates applies array_unique and then uses the
// array key as the template order, and array_unique keeps keys, so a repeated ID
// would leave a gap in the stored order (Centreon develop 9165df980c,
// centreon/src/Core/Host/Application/UseCase/PartialUpdateHost/PartialUpdateHost.php:563
// and :581-585).
func dedupeIDs(ids []int) []int {
	seen := make(map[int]struct{}, len(ids))
	out := make([]int, 0, len(ids))
	for _, id := range ids {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}
