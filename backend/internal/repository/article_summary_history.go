package repository

import "github.com/bytedance/rss-pal/internal/model"

func (r *ArticleRepository) GetSummaryHistory(articleID int) ([]model.ArticleSummaryHistory, error) {
	items := make([]model.ArticleSummaryHistory, 0)
	rows, err := r.db.Query(`SELECT id,article_id,template_id,template_key,template_name,version,
 summary_brief,summary_detailed,entry_point,created_at FROM article_summary_history
 WHERE article_id=$1 ORDER BY created_at DESC,id DESC`, articleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var item model.ArticleSummaryHistory
		if err := rows.Scan(&item.ID, &item.ArticleID, &item.TemplateID, &item.TemplateKey, &item.TemplateName, &item.Version,
			&item.SummaryBrief, &item.SummaryDetailed, &item.EntryPoint, &item.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
