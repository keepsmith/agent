// Package env provides helpers for interacting with the environment.
package env

import (
	"cmp"
	"fmt"
	"os"
	"reflect"
	"strconv"
)

// Load loads environment variables into a struct dst which should have fields
// such as:
//
//	type Config struct {
//	  MyValue string `env:"MY_VALUE"`
//	  MyBool bool    `env:"MY_BOOL"`
//	}
//
// All fields with env tags are required. If any are missing, an error will be
// returned.
func Load(dst any) error {
	v := reflect.ValueOf(dst).Elem()
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		envTag := field.Tag.Get("env")
		if envTag == "" {
			continue
		}
		optionalTag := field.Tag.Get("optional")
		val := os.Getenv(envTag)
		if val == "" && optionalTag != "true" {
			return fmt.Errorf("missing or empty environment variable: %q", envTag)
		}
		switch field.Type.Kind() {
		case reflect.String:
			v.Field(i).SetString(val)
		case reflect.Int, reflect.Int64:
			n, err := strconv.ParseInt(cmp.Or(val, "0"), 10, 64)
			if err != nil {
				return fmt.Errorf("field %s: %w", field.Name, err)
			}
			v.Field(i).SetInt(n)
		case reflect.Bool:
			b, err := strconv.ParseBool(cmp.Or(val, "false"))
			if err != nil {
				return fmt.Errorf("field %s: %w", field.Name, err)
			}
			v.Field(i).SetBool(b)
		}
	}
	return nil
}
