package main

/*
#cgo LDFLAGS: -L${SRCDIR} -lduckdb -lstdc++ -lm -ldl
#include "duckdb.h"
#include <stdlib.h>
#include <string.h>
*/
import "C"
import (
	"fmt"
	"sync"
	"unsafe"
)

type DuckDB struct {
	db   C.duckdb_database
	conn C.duckdb_connection
	mu   sync.Mutex
}

type QueryResult struct {
	Columns []string
	Rows    [][]interface{}
	Error   string
}

func openDuckDB(path string) (*DuckDB, error) {
	var db C.duckdb_database
	var conn C.duckdb_connection

	var cPath *C.char
	if path == "" || path == ":memory:" {
		cPath = nil
	} else {
		cPath = C.CString(path)
		defer C.free(unsafe.Pointer(cPath))
	}

	if rc := C.duckdb_open(cPath, &db); rc == C.DuckDBError {
		return nil, fmt.Errorf("failed to open database")
	}
	if rc := C.duckdb_connect(db, &conn); rc == C.DuckDBError {
		C.duckdb_close(&db)
		return nil, fmt.Errorf("failed to connect to database")
	}
	return &DuckDB{db: db, conn: conn}, nil
}

func (d *DuckDB) Close() {
	C.duckdb_disconnect(&d.conn)
	C.duckdb_close(&d.db)
}

func (d *DuckDB) Query(sql string) QueryResult {
	d.mu.Lock()
	defer d.mu.Unlock()

	cSQL := C.CString(sql)
	defer C.free(unsafe.Pointer(cSQL))

	var result C.duckdb_result
	rc := C.duckdb_query(d.conn, cSQL, &result)
	defer C.duckdb_destroy_result(&result)

	if rc == C.DuckDBError {
		errMsg := C.GoString(C.duckdb_result_error(&result))
		return QueryResult{Error: errMsg}
	}

	colCount := int(C.duckdb_column_count(&result))
	rowCount := int(C.duckdb_row_count(&result))

	columns := make([]string, colCount)
	for i := 0; i < colCount; i++ {
		columns[i] = C.GoString(C.duckdb_column_name(&result, C.idx_t(i)))
	}

	rows := make([][]interface{}, rowCount)
	for r := 0; r < rowCount; r++ {
		row := make([]interface{}, colCount)
		for c := 0; c < colCount; c++ {
			if C.duckdb_value_is_null(&result, C.idx_t(c), C.idx_t(r)) {
				row[c] = nil
			} else {
				val := C.duckdb_value_varchar(&result, C.idx_t(c), C.idx_t(r))
				row[c] = C.GoString(val)
				C.duckdb_free(unsafe.Pointer(val))
			}
		}
		rows[r] = row
	}
	return QueryResult{Columns: columns, Rows: rows}
}
