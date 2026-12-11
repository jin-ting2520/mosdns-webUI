/*
 * Copyright (C) 2020-2022, IrineSistiana
 *
 * This file is part of mosdns.
 *
 * mosdns is free software: you can redistribute it and/or modify
 * it under the terms of the GNU General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * mosdns is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU General Public License for more details.
 *
 * You should have received a copy of the GNU General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package server_utils

import (
	"context"
	"fmt"

	"github.com/IrineSistiana/mosdns/v5/coremain"
	"github.com/IrineSistiana/mosdns/v5/pkg/query_context"
	"github.com/IrineSistiana/mosdns/v5/pkg/server"
	"github.com/IrineSistiana/mosdns/v5/pkg/server_handler"
	"github.com/IrineSistiana/mosdns/v5/plugin/executable/sequence"
)

// NewHandler returns a handler that resolves the entry plugin from the active
// plugin generation on every query. This keeps DNS listeners alive across
// config hot reloads: only the plugin graph is rebuilt, the socket stays open.
func NewHandler(bp *coremain.BP, entry string) (server.Handler, error) {
	if !bp.M().EntryExists(entry) {
		return nil, fmt.Errorf("cannot find entry plugin by tag %s", entry)
	}
	entryTag := entry
	entryFn := sequence.ExecutableFunc(func(ctx context.Context, qCtx *query_context.Context) error {
		handle := bp.M().AcquireEntry()
		defer handle.Release()
		p := handle.Get(entryTag)
		exec := sequence.ToExecutable(p)
		if exec == nil {
			return fmt.Errorf("entry plugin %s is not executable in the active generation", entryTag)
		}
		return exec.Exec(ctx, qCtx)
	})
	handlerOpts := server_handler.EntryHandlerOpts{
		Logger: bp.L(),
		Entry:  entryFn,
	}
	return server_handler.NewEntryHandler(handlerOpts), nil
}
