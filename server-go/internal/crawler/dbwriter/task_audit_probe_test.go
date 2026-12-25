package dbwriter

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"holdexar/server-go/internal/derived"
	"holdexar/server-go/internal/store"
)

func TestTaskAuditSnapshotProbe(t *testing.T) {
	path := os.Getenv("HOLDEXAR_TASK_AUDIT_DB")
	if path == "" { t.Skip("snapshot probe") }
	db, err := store.OpenWrite(path)
	if err != nil { t.Fatal(err) }
	defer db.Close()
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil { t.Fatal(err) }
	defer conn.Close()
	rows, err := conn.QueryContext(ctx, `SELECT appid,name,name_en,type FROM games ORDER BY appid LIMIT 300`)
	if err != nil { t.Fatal(err) }
	var ids []int64
	var entries []BatchEntry
	for rows.Next() {
		var id int64
		var name, en, typ sql.NullString
		if err := rows.Scan(&id,&name,&en,&typ); err != nil {t.Fatal(err)}
		ids=append(ids,id)
		g:=gameDataAt(id,name.String,time.Now())
		g.NameEn=&en.String; g.Type=&typ.String
		entries=append(entries,BatchEntry{Game:g,Prices:[]PriceRow{priceRow(id,"CN",19900)}})
	}
	if err := rows.Err(); err != nil { t.Fatal(err) }; rows.Close()
	if _,err := conn.ExecContext(ctx,"BEGIN IMMEDIATE"); err != nil {t.Fatal(err)}
	defer conn.ExecContext(ctx,"ROLLBACK")
	measure:=func(name string,fn func() error){t.Helper(); start:=time.Now(); if err:=fn();err!=nil{t.Fatal(name,err)};t.Log(name,time.Since(start))}
	measure("baselines",func()error{_,_,err:=queryBaselines(ctx,conn,entries);return err})
	measure("derived",func()error{_,err:=derived.UpdatePriceDerived(ctx,conn,ids,derived.Options{Now:time.Now(),History:true});return err})
	w:=NewWriter(db,nil)
	normalized:=make([]gameRowValues,len(entries))
	for i:=range entries { normalized[i]=w.normalizeGame(entries[i].Game,entries[i].Prices) }
	measure("upsert_games",func()error{return upsertGames(ctx,conn,normalized,false)})
	var current []currentRow; var history []historyRow; var catalog []subCatalogRow
	for _,entry:=range entries {cur,hist,cat,_,_:=w.planPriceRows(entry.Prices,baseline{},time.Now(),nil);current=append(current,cur...);history=append(history,hist...);catalog=append(catalog,cat...)}
	measure("upsert_catalog",func()error{return upsertSubCatalog(ctx,conn,catalog)})
	measure("upsert_current",func()error{return upsertCurrentPrices(ctx,conn,current)})
	measure("upsert_history",func()error{return upsertHistory(ctx,conn,history)})
	measure("full_chunk_same_names",func()error{return w.writeChunkTx(ctx,conn,entries)})
	for i:=range entries { name:=*entries[i].Game.Name+" probe"; entries[i].Game.Name=&name }
	measure("full_chunk_changed_names",func()error{return w.writeChunkTx(ctx,conn,entries)})
}
