package insider

// CanReport includes the old role while existing OAuth sessions and bitcoin++
// assignments move to the reporter name.
func (u *User) CanReport() bool {
	return u != nil && (u.hasRole("insider-reporter") || u.hasRole("insider-writer") || u.CanEdit())
}

func (u *User) CanContribute() bool {
	return u != nil && u.hasRole("insider-contributor")
}

func (u *User) OwnsPublication(publication *Publication) bool {
	if u == nil || u.PersonID == "" || publication == nil {
		return false
	}
	for _, author := range publication.Authors {
		if author.PersonID == u.PersonID {
			return true
		}
	}
	return false
}

func (u *User) CanViewPublication(publication *Publication) bool {
	if u == nil || publication == nil {
		return false
	}
	if u.CanReport() {
		return true
	}
	if u.CanContribute() && u.PersonID != "" {
		for _, contributor := range publication.Contributors {
			if contributor.PersonID == u.PersonID {
				return true
			}
		}
	}
	return false
}

func (u *User) CanSchedule(publication *Publication) bool {
	return u.CanEditPublication(publication)
}

// Reviewing another author's work grants suggestions, never a direct save or
// approval. Keep this separate from global reporter/editor role checks.
func (u *User) CanEditPublication(publication *Publication) bool {
	return u != nil && publication != nil && publication.Kind != KindDigest && (u.CanEdit() || (u.CanReport() && u.OwnsPublication(publication)))
}

func (u *User) CanEditPendingRevision(publication *Publication) bool {
	return u.CanViewPublication(publication) && (u.CanEditPublication(publication) || publication.PendingRevision == nil ||
		(u.PersonID != "" && publication.RevisionAuthorID == u.PersonID))
}

func (u *User) CanAssignContributors(publication *Publication) bool {
	return u.CanSchedule(publication)
}

func (u *User) EditorialRole() string {
	switch {
	case u.CanEdit():
		return "Editor"
	case u.CanReport():
		return "Reporter"
	case u.CanContribute():
		return "Contributor"
	default:
		return "Reader"
	}
}
