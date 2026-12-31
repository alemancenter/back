package models

import "testing"

func TestNewsAndPostsHaveSeparateAddresses(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{PostPath("jo", PostKindNews, 5), "/jo/news/5"},
		{PostPath("jo", PostKindPost, 5), "/jo/posts/5"},
		{PostPath("sa", "", 5), "/sa/posts/5"},
		{PostEditPath(PostKindNews, 5), "/dashboard/news/5/edit"},
		{PostEditPath(PostKindPost, 5), "/dashboard/posts/5/edit"},
	} {
		if c.got != c.want {
			t.Errorf("got %s, want %s", c.got, c.want)
		}
	}
}
