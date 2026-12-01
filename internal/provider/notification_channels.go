package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const defaultAtatusBaseURL = "https://www.atatus.com"

var emailAddressRegex = regexp.MustCompile(`^[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}$`)

type NotificationChannelSettings struct {
	Recipient    string `json:"recipient,omitempty"`
	URL          string `json:"url,omitempty"`
	Channel      string `json:"channel,omitempty"`
	ChannelName  string `json:"channelName,omitempty"`
	SlackChannel string `json:"slackChannel,omitempty"`
}

type NotificationChannel struct {
	ID        string                      `json:"_id"`
	Name      string                      `json:"name"`
	Type      string                      `json:"type"`
	AccountID string                      `json:"accountId"`
	Settings  NotificationChannelSettings `json:"settings"`
}

type emailOnlyValidator struct{}

func (v emailOnlyValidator) Description(ctx context.Context) string {
	return "Must be a valid email format (e.g. user@example.com)"
}

func (v emailOnlyValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v emailOnlyValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	raw := req.ConfigValue.ValueString()
	trimmed := strings.TrimSpace(raw)
	if !emailAddressRegex.MatchString(trimmed) {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid Email Format",
			fmt.Sprintf("Must be a valid email format (e.g. user@example.com), got: %s", raw),
		)
	}
}

type slackChannelValidator struct{}

func (v slackChannelValidator) Description(ctx context.Context) string {
	return "Must be a non-empty Slack channel name (e.g. critical-devops or #critical-devops)"
}

func (v slackChannelValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v slackChannelValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	raw := req.ConfigValue.ValueString()
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid Slack Channel Name",
			"Slack channel name must not be empty (e.g. critical-devops).",
		)
		return
	}

	if strings.Contains(trimmed, "@") {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid Slack Channel Name",
			fmt.Sprintf("Value '%s' looks like an email address. Use 'emails' or 'notification_channels' for emails, and provide a Slack channel name (e.g. critical-devops) in 'slack'.", raw),
		)
	}
}

type emailOrSlackChannelValidator struct{}

func (v emailOrSlackChannelValidator) Description(ctx context.Context) string {
	return "Must be a valid email address (e.g. user@example.com) or a Slack channel name (e.g. critical-devops)"
}

func (v emailOrSlackChannelValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v emailOrSlackChannelValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	raw := req.ConfigValue.ValueString()
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid Notification Channel Value",
			"Notification target must not be empty. Provide an email address (e.g. user@example.com) or a Slack channel name (e.g. critical-devops).",
		)
		return
	}

	if strings.Contains(trimmed, "@") && !emailAddressRegex.MatchString(trimmed) {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid Email Format",
			fmt.Sprintf("Value containing '@' must be a valid email format (e.g. user@example.com), got: %s", raw),
		)
	}
}

func emailListValidators() []validator.List {
	return []validator.List{
		listvalidator.ValueStringsAre(emailOnlyValidator{}),
	}
}

func slackChannelListValidators() []validator.List {
	return []validator.List{
		listvalidator.ValueStringsAre(slackChannelValidator{}),
	}
}

func notificationChannelListValidators() []validator.List {
	return []validator.List{
		listvalidator.ValueStringsAre(emailOrSlackChannelValidator{}),
	}
}

func fetchNotificationChannelsFromAPI(ctx context.Context, client *http.Client, baseURL, authType, apiKey string) ([]NotificationChannel, error) {
	if client == nil || apiKey == "" {
		return nil, fmt.Errorf("provider client is not configured")
	}

	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = defaultAtatusBaseURL
	}

	apiURL := fmt.Sprintf("%s/v2/channels", base)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("User-Agent", "terraform-provider-atatus")
	if authType == "cookie" {
		httpReq.Header.Set("Cookie", apiKey)
	} else {
		httpReq.Header.Set("X-API-KEY", apiKey)
	}

	httpResp, err := client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("failed to query notification channels: %w", err)
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		respBytes, _ := io.ReadAll(httpResp.Body)
		return nil, fmt.Errorf("channels API error HTTP %d: %s", httpResp.StatusCode, string(respBytes))
	}

	var channels []NotificationChannel
	if err := json.NewDecoder(httpResp.Body).Decode(&channels); err != nil {
		return nil, fmt.Errorf("failed to decode channels response: %w", err)
	}

	return channels, nil
}

func isEmailChannel(ch NotificationChannel) bool {
	return strings.EqualFold(strings.TrimSpace(ch.Type), "EMAIL")
}

func isSlackChannel(ch NotificationChannel) bool {
	return strings.Contains(strings.ToUpper(strings.TrimSpace(ch.Type)), "SLACK")
}

func emailChannelIdentifier(ch NotificationChannel) string {
	rec := strings.TrimSpace(ch.Settings.Recipient)
	if rec == "" {
		rec = strings.TrimSpace(ch.Name)
	}
	return rec
}

func normalizeSlackChannelName(name string) string {
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(name)), "#")
}

func slackChannelCandidates(ch NotificationChannel) []string {
	rawCandidates := []string{
		ch.Name,
		ch.Settings.Channel,
		ch.Settings.ChannelName,
		ch.Settings.SlackChannel,
		ch.Settings.Recipient,
	}
	return deduplicateStrings(rawCandidates)
}

func slackChannelDisplayName(ch NotificationChannel) string {
	candidates := slackChannelCandidates(ch)
	if len(candidates) == 0 {
		return ""
	}
	return candidates[0]
}

func slackChannelMatches(ch NotificationChannel, target string) bool {
	clean := strings.ToLower(strings.TrimSpace(target))
	if clean == "" {
		return false
	}
	norm := normalizeSlackChannelName(target)
	for _, cand := range slackChannelCandidates(ch) {
		if strings.ToLower(cand) == clean {
			return true
		}
		if norm != "" && normalizeSlackChannelName(cand) == norm {
			return true
		}
	}
	return false
}

type channelIndexes struct {
	emailToID       map[string]string
	availableEmails []string
	slackExactToID  map[string]string
	slackNormToID   map[string]string
	availableSlack  []string
}

func buildChannelIndexes(channels []NotificationChannel) channelIndexes {
	idx := channelIndexes{
		emailToID:      make(map[string]string),
		slackExactToID: make(map[string]string),
		slackNormToID:  make(map[string]string),
	}

	for _, ch := range channels {
		switch {
		case isEmailChannel(ch):
			rec := emailChannelIdentifier(ch)
			if rec != "" {
				key := strings.ToLower(rec)
				if _, exists := idx.emailToID[key]; !exists {
					idx.emailToID[key] = ch.ID
				}
				idx.availableEmails = append(idx.availableEmails, rec)
			}
		case isSlackChannel(ch):
			for _, cand := range slackChannelCandidates(ch) {
				exact := strings.ToLower(cand)
				if _, exists := idx.slackExactToID[exact]; !exists {
					idx.slackExactToID[exact] = ch.ID
				}
				norm := normalizeSlackChannelName(cand)
				if norm != "" {
					if _, exists := idx.slackNormToID[norm]; !exists {
						idx.slackNormToID[norm] = ch.ID
					}
				}
			}
			if disp := slackChannelDisplayName(ch); disp != "" {
				sc := strings.TrimSpace(ch.Settings.Channel)
				if sc != "" && normalizeSlackChannelName(sc) != normalizeSlackChannelName(disp) {
					idx.availableSlack = append(idx.availableSlack, fmt.Sprintf("%s (%s)", disp, sc))
				} else {
					idx.availableSlack = append(idx.availableSlack, disp)
				}
			}
		}
	}

	return idx
}

func (idx channelIndexes) resolveEmail(raw string) (string, error) {
	clean := strings.ToLower(strings.TrimSpace(raw))
	if id, ok := idx.emailToID[clean]; ok {
		return id, nil
	}
	if len(idx.availableEmails) > 0 {
		return "", fmt.Errorf("no email notification channel found for '%s' in Atatus account. Please create this notification channel in Atatus first. Available email channels in account: [%s]", raw, strings.Join(idx.availableEmails, ", "))
	}
	return "", fmt.Errorf("no email notification channel found for '%s' in Atatus account. Please create this notification channel in Atatus first", raw)
}

func (idx channelIndexes) resolveSlack(raw string) (string, error) {
	exact := strings.ToLower(strings.TrimSpace(raw))
	if id, ok := idx.slackExactToID[exact]; ok {
		return id, nil
	}
	if norm := normalizeSlackChannelName(raw); norm != "" {
		if id, ok := idx.slackNormToID[norm]; ok {
			return id, nil
		}
	}
	if len(idx.availableSlack) > 0 {
		return "", fmt.Errorf("no Slack notification channel found for '%s' in Atatus account. Please create this notification channel in Atatus first. Available Slack channels in account: [%s]", raw, strings.Join(idx.availableSlack, ", "))
	}
	return "", fmt.Errorf("no Slack notification channel found for '%s' in Atatus account. Please create this notification channel in Atatus first", raw)
}

func resolveEmailsOnlyToChannelIDs(channels []NotificationChannel, emails []string) ([]string, error) {
	if len(emails) == 0 {
		return nil, nil
	}
	idx := buildChannelIndexes(channels)
	var resolved []string
	for _, raw := range emails {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		id, err := idx.resolveEmail(raw)
		if err != nil {
			return nil, err
		}
		resolved = append(resolved, id)
	}
	return resolved, nil
}

func resolveSlackOnlyToChannelIDs(channels []NotificationChannel, slackNames []string) ([]string, error) {
	if len(slackNames) == 0 {
		return nil, nil
	}
	idx := buildChannelIndexes(channels)
	var resolved []string
	for _, raw := range slackNames {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		id, err := idx.resolveSlack(raw)
		if err != nil {
			return nil, err
		}
		resolved = append(resolved, id)
	}
	return resolved, nil
}

func resolveNotificationTargetsToChannelIDs(channels []NotificationChannel, targets []string) ([]string, error) {
	if len(targets) == 0 {
		return nil, nil
	}
	idx := buildChannelIndexes(channels)
	var resolved []string
	for _, raw := range targets {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if strings.Contains(trimmed, "@") {
			id, err := idx.resolveEmail(raw)
			if err != nil {
				return nil, err
			}
			resolved = append(resolved, id)
		} else {
			id, err := idx.resolveSlack(raw)
			if err != nil {
				return nil, err
			}
			resolved = append(resolved, id)
		}
	}
	return resolved, nil
}

type notificationLists struct {
	ChannelIDs           []string
	Emails               []string
	Slack                []string
	NotificationChannels []string
	AllAPIChannelIDs     []string
}

func validateNotificationInputs(ctx context.Context, fetchFn func(context.Context) ([]NotificationChannel, error), emailsList, slackList, notifChannelsList types.List) diag.Diagnostics {
	var diags diag.Diagnostics

	emails, emDiags := getStringListValues(ctx, emailsList)
	diags.Append(emDiags...)

	slackNames, slDiags := getStringListValues(ctx, slackList)
	diags.Append(slDiags...)

	notifTargets, ncDiags := getStringListValues(ctx, notifChannelsList)
	diags.Append(ncDiags...)

	if diags.HasError() || (len(emails) == 0 && len(slackNames) == 0 && len(notifTargets) == 0) {
		return diags
	}

	channels, err := fetchFn(ctx)
	if err != nil {
		diags.AddError("Invalid Notification Channel", err.Error())
		return diags
	}

	if _, err := resolveEmailsOnlyToChannelIDs(channels, emails); err != nil {
		diags.AddError("Invalid Email Notification Channel", err.Error())
		return diags
	}
	if _, err := resolveSlackOnlyToChannelIDs(channels, slackNames); err != nil {
		diags.AddError("Invalid Slack Notification Channel", err.Error())
		return diags
	}
	if _, err := resolveNotificationTargetsToChannelIDs(channels, notifTargets); err != nil {
		diags.AddError("Invalid Notification Channel", err.Error())
		return diags
	}

	return diags
}

func prepareNotificationLists(ctx context.Context, fetchFn func(context.Context) ([]NotificationChannel, error), channelIDsList, emailsList, slackList, notifChannelsList types.List) (notificationLists, diag.Diagnostics) {
	var diags diag.Diagnostics
	var result notificationLists

	channelSlice, chDiags := getStringListValues(ctx, channelIDsList)
	diags.Append(chDiags...)

	emailSlice, emDiags := getStringListValues(ctx, emailsList)
	diags.Append(emDiags...)

	slackSlice, slDiags := getStringListValues(ctx, slackList)
	diags.Append(slDiags...)

	notifSlice, ncDiags := getStringListValues(ctx, notifChannelsList)
	diags.Append(ncDiags...)

	if diags.HasError() {
		return result, diags
	}

	result.ChannelIDs = channelSlice
	result.Emails = emailSlice
	result.Slack = slackSlice
	result.NotificationChannels = notifSlice

	combined := make([]string, 0, len(channelSlice)+len(emailSlice)+len(slackSlice)+len(notifSlice))
	combined = append(combined, channelSlice...)

	if len(emailSlice) > 0 || len(slackSlice) > 0 || len(notifSlice) > 0 {
		channels, err := fetchFn(ctx)
		if err != nil {
			diags.AddError("Notification Channel Resolution Error", err.Error())
			return result, diags
		}

		if len(emailSlice) > 0 {
			ids, err := resolveEmailsOnlyToChannelIDs(channels, emailSlice)
			if err != nil {
				diags.AddError("Email Resolution Error", err.Error())
				return result, diags
			}
			combined = append(combined, ids...)
		}
		if len(slackSlice) > 0 {
			ids, err := resolveSlackOnlyToChannelIDs(channels, slackSlice)
			if err != nil {
				diags.AddError("Slack Resolution Error", err.Error())
				return result, diags
			}
			combined = append(combined, ids...)
		}
		if len(notifSlice) > 0 {
			ids, err := resolveNotificationTargetsToChannelIDs(channels, notifSlice)
			if err != nil {
				diags.AddError("Notification Channel Resolution Error", err.Error())
				return result, diags
			}
			combined = append(combined, ids...)
		}
	}

	result.AllAPIChannelIDs = deduplicateStrings(combined)
	if result.AllAPIChannelIDs == nil {
		result.AllAPIChannelIDs = []string{}
	}
	return result, diags
}

type resolvedNotificationItem struct {
	value   string
	prevIdx int
}

func orderResolvedItems(items []resolvedNotificationItem) []string {
	if len(items) == 0 {
		return nil
	}
	var matchedExisting []resolvedNotificationItem
	var newlyDiscovered []string
	for _, item := range items {
		if item.prevIdx >= 0 {
			matchedExisting = append(matchedExisting, item)
		} else {
			newlyDiscovered = append(newlyDiscovered, item.value)
		}
	}
	sort.Slice(matchedExisting, func(i, j int) bool {
		return matchedExisting[i].prevIdx < matchedExisting[j].prevIdx
	})
	ordered := make([]string, 0, len(items))
	for _, item := range matchedExisting {
		ordered = append(ordered, item.value)
	}
	ordered = append(ordered, newlyDiscovered...)
	return ordered
}

func resolveChannelIDsToAllTargets(channels []NotificationChannel, apiChannelIDs, prevChannelIDs, prevEmails, prevSlack, prevNotifChannels []string) notificationLists {
	var out notificationLists
	if len(apiChannelIDs) == 0 {
		return out
	}

	prevChannelIDSet := make(map[string]bool, len(prevChannelIDs))
	for _, id := range prevChannelIDs {
		if clean := strings.TrimSpace(id); clean != "" {
			prevChannelIDSet[clean] = true
		}
	}

	idToChannel := make(map[string]NotificationChannel, len(channels))
	for _, ch := range channels {
		idToChannel[ch.ID] = ch
	}

	usedEmails := make([]bool, len(prevEmails))
	usedSlack := make([]bool, len(prevSlack))
	usedNotif := make([]bool, len(prevNotifChannels))

	var emailItems []resolvedNotificationItem
	var slackItems []resolvedNotificationItem
	var notifItems []resolvedNotificationItem

	for _, id := range apiChannelIDs {
		if prevChannelIDSet[id] {
			out.ChannelIDs = append(out.ChannelIDs, id)
			continue
		}

		ch, ok := idToChannel[id]
		if !ok {
			out.ChannelIDs = append(out.ChannelIDs, id)
			continue
		}

		switch {
		case isEmailChannel(ch):
			rec := emailChannelIdentifier(ch)
			if rec == "" {
				out.ChannelIDs = append(out.ChannelIDs, id)
				continue
			}

			if val, idx, matched := matchEmailInPriorList(prevEmails, usedEmails, rec); matched {
				emailItems = append(emailItems, resolvedNotificationItem{value: val, prevIdx: idx})
			} else if val, idx, matched := matchEmailInPriorList(prevNotifChannels, usedNotif, rec); matched {
				notifItems = append(notifItems, resolvedNotificationItem{value: val, prevIdx: idx})
			} else {
				emailItems = append(emailItems, resolvedNotificationItem{value: rec, prevIdx: -1})
			}

		case isSlackChannel(ch):
			if val, idx, matched := matchSlackInPriorList(prevSlack, usedSlack, ch); matched {
				slackItems = append(slackItems, resolvedNotificationItem{value: val, prevIdx: idx})
			} else if val, idx, matched := matchSlackInPriorList(prevNotifChannels, usedNotif, ch); matched {
				notifItems = append(notifItems, resolvedNotificationItem{value: val, prevIdx: idx})
			} else if disp := slackChannelDisplayName(ch); disp != "" {
				slackItems = append(slackItems, resolvedNotificationItem{value: disp, prevIdx: -1})
			} else {
				out.ChannelIDs = append(out.ChannelIDs, id)
			}

		default:
			out.ChannelIDs = append(out.ChannelIDs, id)
		}
	}

	out.Emails = orderResolvedItems(emailItems)
	out.Slack = orderResolvedItems(slackItems)
	out.NotificationChannels = orderResolvedItems(notifItems)
	return out
}

func matchEmailInPriorList(prior []string, used []bool, targetEmail string) (string, int, bool) {
	for idx, val := range prior {
		if used[idx] || !strings.Contains(val, "@") {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(val), targetEmail) {
			used[idx] = true
			return val, idx, true
		}
	}
	return "", -1, false
}

func matchSlackInPriorList(prior []string, used []bool, ch NotificationChannel) (string, int, bool) {
	for idx, val := range prior {
		if used[idx] || strings.Contains(val, "@") {
			continue
		}
		if slackChannelMatches(ch, val) {
			used[idx] = true
			return val, idx, true
		}
	}
	return "", -1, false
}

func resolveNotificationStateOnRead(ctx context.Context, fetchFn func(context.Context) ([]NotificationChannel, error), apiChannelIDs []string, prevChannelIDsList, prevEmailsList, prevSlackList, prevNotifChannelsList types.List) (notificationLists, error) {
	if len(apiChannelIDs) == 0 {
		return notificationLists{}, nil
	}

	channels, err := fetchFn(ctx)
	if err != nil {
		return notificationLists{}, err
	}

	prevChannelIDs, _ := getStringListValues(ctx, prevChannelIDsList)
	prevEmails, _ := getStringListValues(ctx, prevEmailsList)
	prevSlack, _ := getStringListValues(ctx, prevSlackList)
	prevNotifChannels, _ := getStringListValues(ctx, prevNotifChannelsList)

	return resolveChannelIDsToAllTargets(channels, apiChannelIDs, prevChannelIDs, prevEmails, prevSlack, prevNotifChannels), nil
}

func getStringListValues(ctx context.Context, list types.List) ([]string, diag.Diagnostics) {
	var diags diag.Diagnostics
	result := []string{}
	if list.IsNull() || list.IsUnknown() {
		return result, diags
	}

	var elements []types.String
	diags.Append(list.ElementsAs(ctx, &elements, false)...)
	if diags.HasError() {
		return result, diags
	}

	for _, el := range elements {
		if !el.IsNull() && !el.IsUnknown() && el.ValueString() != "" {
			result = append(result, el.ValueString())
		}
	}
	return result, diags
}

func preserveListOrNull(ctx context.Context, items []string, existing types.List) (types.List, diag.Diagnostics) {
	if len(items) == 0 {
		if !existing.IsNull() && !existing.IsUnknown() {
			return types.ListValueFrom(ctx, types.StringType, []string{})
		}
		return types.ListNull(types.StringType), nil
	}
	return types.ListValueFrom(ctx, types.StringType, items)
}

func applyNotificationLists(ctx context.Context, lists notificationLists, channelIDsAttr, emailsAttr, slackAttr, notifChannelsAttr *types.List) diag.Diagnostics {
	var diags diag.Diagnostics

	chList, chDiags := preserveListOrNull(ctx, lists.ChannelIDs, *channelIDsAttr)
	diags.Append(chDiags...)
	*channelIDsAttr = chList

	emList, emDiags := preserveListOrNull(ctx, lists.Emails, *emailsAttr)
	diags.Append(emDiags...)
	*emailsAttr = emList

	slList, slDiags := preserveListOrNull(ctx, lists.Slack, *slackAttr)
	diags.Append(slDiags...)
	*slackAttr = slList

	ncList, ncDiags := preserveListOrNull(ctx, lists.NotificationChannels, *notifChannelsAttr)
	diags.Append(ncDiags...)
	*notifChannelsAttr = ncList

	return diags
}
