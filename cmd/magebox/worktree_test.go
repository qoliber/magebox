package main

import "testing"

func TestSQLString(t *testing.T) {
	if got := sqlString(`it's \ ok`); got != `'it\'s \\ ok'` {
		t.Errorf("sqlString = %s", got)
	}
}
