package message

import (
	"database/sql"
	"fmt"
	"strings"
)

// The starred view lists the starred mail of every folder of every enabled
// account, except Trash and Spam. Like the other lists it shows conversations:
// one row per thread and account, even if the thread is starred in several
// folders.
//
// starred holds the starred messages themselves. Gmail shows the same message
// again in "All Mail" and "Starred"; such a copy only counts if no starred
// copy exists in a folder closer to the user.
//
// home is the folder a conversation opens in: the one with its latest starred
// message, and Sent or Drafts only if nothing else is starred (opening a
// conversation adds those two anyway).
const starredCTE = `
	WITH ranked AS (
		SELECT m.id, m.account_id, m.folder_id, m.message_id, m.date, f.folder_type,
			COALESCE(m.thread_id, m.id) AS tid,
			CASE f.folder_type WHEN 'starred' THEN 2 WHEN 'all' THEN 1 ELSE 0 END AS distance
		FROM messages m
		INNER JOIN folders f ON m.folder_id = f.id AND f.folder_type NOT IN ('trash', 'spam')
		INNER JOIN accounts a ON f.account_id = a.id AND a.enabled = 1
		WHERE m.is_starred = 1
	),
	starred AS MATERIALIZED (
		SELECT r.id, r.account_id, r.folder_id, r.date, r.folder_type, r.tid
		FROM ranked r
		WHERE r.distance = 0 OR COALESCE(r.message_id, '') = '' OR NOT EXISTS (
			SELECT 1 FROM ranked c
			WHERE c.account_id = r.account_id AND c.message_id = r.message_id AND c.distance < r.distance
		)
	),
	home AS MATERIALIZED (
		SELECT tid, account_id, folder_id FROM (
			SELECT tid, account_id, folder_id, ROW_NUMBER() OVER (
				PARTITION BY tid, account_id
				ORDER BY folder_type IN ('sent', 'drafts'), date DESC, id
			) AS position
			FROM starred
		) WHERE position = 1
	)`

// starredConversations joins the messages of each starred conversation: its
// thread in the home folder, plus what is starred elsewhere, so that removing
// the star from a row removes it everywhere. The unary plus keeps SQLite on
// the thread index instead of walking a whole account per conversation.
const starredConversations = `
	FROM home h
	INNER JOIN messages m ON (m.thread_id = h.tid OR m.id = h.tid)
		AND COALESCE(m.thread_id, m.id) = h.tid
		AND +m.account_id = h.account_id
		AND (+m.folder_id = h.folder_id OR m.id IN (SELECT id FROM starred))
	INNER JOIN folders f ON f.id = h.folder_id
	INNER JOIN accounts a ON a.id = h.account_id
	GROUP BY h.tid, h.account_id`

// ListConversationsStarred returns the conversations of the starred view.
func (s *Store) ListConversationsStarred(offset, limit int, sortOrder, filter string) ([]*Conversation, error) {
	direction := "DESC"
	if sortOrder == "oldest" {
		direction = "ASC"
	}

	query := starredCTE + `
		SELECT
			h.tid,
			MIN(m.subject),
			MAX(m.snippet),
			COUNT(*),
			SUM(CASE WHEN m.is_read = 0 THEN 1 ELSE 0 END),
			MAX(CASE WHEN m.has_attachments = 1 THEN 1 ELSE 0 END),
			MAX(CASE WHEN m.is_starred = 1 THEN 1 ELSE 0 END),
			MAX(m.date) AS latest_date,
			GROUP_CONCAT(m.id),
			MAX(CASE WHEN m.smime_encrypted = 1 OR m.pgp_encrypted = 1 THEN 1 ELSE 0 END),
			a.id, a.name, a.color, f.id, f.name, f.folder_type,
			json_group_array(json_object('name', m.from_name, 'email', m.from_email, 'date', m.date, 'snippet', m.snippet)),
			json_group_array(json(CASE WHEN json_valid(m.to_list) THEN m.to_list ELSE '[]' END))` +
		starredConversations + filterHavingClause(filter, "m.") + `
		ORDER BY latest_date ` + direction + `
		LIMIT ? OFFSET ?`

	rows, err := s.db.Query(query, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("failed to query starred conversations: %w", err)
	}
	defer rows.Close()

	var conversations []*Conversation
	for rows.Next() {
		c := &Conversation{}
		var subject, snippet, latestDate, messageIDs, senders, recipients sql.NullString
		if err := rows.Scan(
			&c.ThreadID, &subject, &snippet, &c.MessageCount, &c.UnreadCount,
			&c.HasAttachments, &c.IsStarred, &latestDate, &messageIDs, &c.IsEncrypted,
			&c.AccountID, &c.AccountName, &c.AccountColor, &c.FolderID, &c.FolderName, &c.FolderType,
			&senders, &recipients,
		); err != nil {
			return nil, fmt.Errorf("failed to scan starred conversation: %w", err)
		}

		c.Subject = subject.String
		c.Snippet = snippet.String
		if latestDate.String != "" {
			c.LatestDate = parseTimeString(latestDate.String)
		}
		if messageIDs.String != "" {
			c.MessageIDs = strings.Split(messageIDs.String, ",")
		}
		participants, latestSnippet := parseParticipantsJSON(senders.String)
		c.Participants = participants
		if latestSnippet != "" {
			c.Snippet = latestSnippet
		}
		// Sent and Drafts show who the mail goes to, as in their own lists.
		if c.FolderType == "sent" || c.FolderType == "drafts" {
			c.Participants = parseAggregatedToListJSON(recipients.String)
		}

		conversations = append(conversations, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read starred conversations: %w", err)
	}
	s.markOpenDrafts("", conversations)
	return conversations, nil
}

// CountConversationsStarred returns how many conversations the starred view has.
func (s *Store) CountConversationsStarred(filter string) (int, error) {
	query := starredCTE + `
		SELECT COUNT(*) FROM (SELECT 1` + starredConversations + filterHavingClause(filter, "m.") + `)`

	var count int
	if err := s.db.QueryRow(query).Scan(&count); err != nil {
		return 0, fmt.Errorf("failed to count starred conversations: %w", err)
	}
	return count, nil
}

// SearchConversationsStarred searches the starred messages and returns the
// matching conversations with the total count.
func (s *Store) SearchConversationsStarred(query string, offset, limit int, filter string) ([]*ConversationSearchResult, int, error) {
	if strings.TrimSpace(query) == "" {
		return nil, 0, nil
	}
	ftsQuery := prepareFTSQuery(query)

	matches := `
		FROM starred s
		INNER JOIN home h ON h.tid = s.tid AND h.account_id = s.account_id
		INNER JOIN messages m ON m.id = s.id
		INNER JOIN messages_fts fts ON m.rowid = fts.rowid
		INNER JOIN folders f ON f.id = h.folder_id
		INNER JOIN accounts a ON a.id = h.account_id
		WHERE messages_fts MATCH ?
		GROUP BY h.tid, h.account_id` + filterHavingClause(filter, "m.")

	var total int
	if err := s.db.QueryRow(starredCTE+` SELECT COUNT(*) FROM (SELECT 1`+matches+`)`, ftsQuery).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("failed to count starred search results: %w", err)
	}
	if total == 0 {
		return nil, 0, nil
	}

	rows, err := s.db.Query(starredCTE+`
		SELECT
			h.tid,
			MIN(m.subject),
			MAX(m.snippet),
			MIN(m.from_name),
			COUNT(*),
			SUM(CASE WHEN m.is_read = 0 THEN 1 ELSE 0 END),
			MAX(CASE WHEN m.has_attachments = 1 THEN 1 ELSE 0 END),
			1,
			MAX(m.date) AS latest_date,
			GROUP_CONCAT(m.id),
			MAX(CASE WHEN m.smime_encrypted = 1 OR m.pgp_encrypted = 1 THEN 1 ELSE 0 END),
			a.id, a.name, a.color, f.id, f.name, f.folder_type,
			json_group_array(json_object('name', m.from_name, 'email', m.from_email, 'date', m.date, 'snippet', m.snippet))`+
		matches+`
		ORDER BY latest_date DESC
		LIMIT ? OFFSET ?`, ftsQuery, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to search starred conversations: %w", err)
	}
	defer rows.Close()

	results, err := scanConversationSearchRows(rows, query)
	if err != nil {
		return nil, 0, err
	}
	return results, total, nil
}
