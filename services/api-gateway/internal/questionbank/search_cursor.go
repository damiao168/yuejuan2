package questionbank

import (
	"strconv"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/pagination"
	"github.com/google/uuid"
)

// SDK 会省略空查询参数，使用显式首屏值区分游标请求与旧偏移请求。
const firstSearchCursor = "start"

type searchPosition struct {
	versionTime time.Time
	versionID   string
	itemCode    string
	itemID      string
	versionNo   int
}

func decodeSearchPosition(order, value string) (searchPosition, error) {
	if value == "" || value == firstSearchCursor {
		return searchPosition{}, nil
	}
	if order == "item_code_asc" {
		parts, err := pagination.DecodeParts(value, 4)
		if err != nil || len(parts) == 0 || parts[0] != order || !codePattern.MatchString(parts[1]) {
			return searchPosition{}, ErrInvalidInput
		}
		itemID, idErr := uuid.Parse(parts[2])
		versionNo, numberErr := strconv.ParseInt(parts[3], 10, 32)
		if idErr != nil || numberErr != nil || versionNo <= 0 {
			return searchPosition{}, ErrInvalidInput
		}
		return searchPosition{itemCode: parts[1], itemID: itemID.String(), versionNo: int(versionNo)}, nil
	}
	parts, err := pagination.DecodeParts(value, 3)
	if err != nil || len(parts) == 0 || parts[0] != order {
		return searchPosition{}, ErrInvalidInput
	}
	at, timeErr := time.Parse(time.RFC3339Nano, parts[1])
	versionID, idErr := uuid.Parse(parts[2])
	if timeErr != nil || at.IsZero() || idErr != nil {
		return searchPosition{}, ErrInvalidInput
	}
	return searchPosition{versionTime: at, versionID: versionID.String()}, nil
}

func (p searchPosition) located() bool {
	return p.itemID != "" || p.versionID != ""
}

func positionOfSearchItem(item SearchItem, order string) searchPosition {
	if order == "item_code_asc" {
		return searchPosition{itemCode: item.Item.ItemCode, itemID: item.Item.ID, versionNo: item.Version.VersionNo}
	}
	at := item.Version.UpdatedAt
	if order == "created_desc" {
		at = item.Version.CreatedAt
	}
	return searchPosition{versionTime: at, versionID: item.Version.ID}
}

func (p searchPosition) before(next searchPosition) bool {
	if p.itemID != "" {
		if p.itemCode != next.itemCode {
			return p.itemCode < next.itemCode
		}
		if p.itemID != next.itemID {
			return p.itemID < next.itemID
		}
		return p.versionNo > next.versionNo
	}
	if p.versionTime.Equal(next.versionTime) {
		return p.versionID < next.versionID
	}
	return p.versionTime.After(next.versionTime)
}

// SearchItems 多读一条来判断是否有下一页。游标基于最后返回的记录，额外读取的记录留给下一页。
func finishSearchCursorPage(page *SearchPage, order string) {
	if len(page.Items) <= page.Limit {
		return
	}
	page.Items = page.Items[:page.Limit]
	position := positionOfSearchItem(page.Items[page.Limit-1], order)
	if order == "item_code_asc" {
		page.NextCursor = pagination.EncodeParts(order, position.itemCode, position.itemID, strconv.Itoa(position.versionNo))
		return
	}
	page.NextCursor = pagination.EncodeParts(order, position.versionTime.UTC().Format(time.RFC3339Nano), position.versionID)
}
