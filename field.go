// Copyright 2023 Cory Lutton
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//  http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package go5250

import "fmt"

// Field describes a field on the 5250 screen. Row and Col are 1-based.
type Field struct {
	Row     int
	Col     int
	Format1 byte
	Format2 byte
	Attrib  byte
	Length  int
	Value   string
}

func (f Field) String() string {
	return fmt.Sprintf("Field-R/C-%d:%d-Len-%d-Val-%s", f.Row, f.Col, f.Length, f.Value)
}
