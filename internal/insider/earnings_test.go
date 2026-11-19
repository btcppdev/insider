package insider

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestAuthorEarningsPreferencesAreProspectiveAndAppendOnly(t *testing.T) {
	store := NewMemoryStore()
	personID := "writer-21"
	if _, err := store.AuthorEarningsPreference(context.Background(), personID); err != ErrNotFound {
		t.Fatalf("missing preference = %v", err)
	}
	self := DefaultAuthorEarningsPreference(personID)
	if err := store.SaveAuthorEarningsPreference(context.Background(), self); err != nil {
		t.Fatal(err)
	}
	charity := &AuthorEarningsPreference{
		PersonID: personID, Destination: EarningsToCharity,
		CharityID: "opensats", AllocationBPS: 10_000,
	}
	if err := store.SaveAuthorEarningsPreference(context.Background(), charity); err != nil {
		t.Fatal(err)
	}
	current, err := store.AuthorEarningsPreference(context.Background(), personID)
	if err != nil || current.ID != charity.ID || current.Destination != EarningsToCharity || current.CharityID != "opensats" {
		t.Fatalf("current preference = %#v, %v", current, err)
	}
	if len(store.earningsPreferences[personID]) != 2 || store.earningsPreferences[personID][0].ID != self.ID {
		t.Fatalf("preference history was overwritten: %#v", store.earningsPreferences[personID])
	}
}

func TestEarningsSettingsSaveAuthorDirection(t *testing.T) {
	store := NewMemoryStore()
	server := NewServer(ServerConfig{BaseURL: "http://example.test", BitcoinPlusPlus: "https://btcpp.dev"}, store, log.New(io.Discard, "", 0))
	user := &User{Author: Author{PersonID: "writer-21", Name: "Writer"}, Roles: []string{"insider-writer"}}
	cookieRecorder := httptest.NewRecorder()
	server.sessions.Create(cookieRecorder, user)
	cookie := cookieRecorder.Result().Cookies()[0]

	pageRequest := httptest.NewRequest(http.MethodGet, "/studio/earnings", nil)
	pageRequest.AddCookie(cookie)
	pageResponse := httptest.NewRecorder()
	server.Routes().ServeHTTP(pageResponse, pageRequest)
	if pageResponse.Code != http.StatusOK || !strings.Contains(pageResponse.Body.String(), `value="author"`) || strings.Contains(pageResponse.Body.String(), "OpenSats") || strings.Contains(pageResponse.Body.String(), "Earnings &amp; giving") {
		t.Fatalf("earnings page = %d: %s", pageResponse.Code, pageResponse.Body.String())
	}
	_, csrf := server.sessions.Current(pageRequest)
	form := url.Values{"csrf": {csrf}, "destination": {"author"}}
	request := httptest.NewRequest(http.MethodPost, "/studio/earnings", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("save preference = %d: %s", response.Code, response.Body.String())
	}
	preference, err := store.AuthorEarningsPreference(context.Background(), user.PersonID)
	if err != nil || preference.Destination != EarningsToAuthor || preference.CharityID != "" || preference.AllocationBPS != 0 {
		t.Fatalf("saved preference = %#v, %v", preference, err)
	}
}
