package services

import (
	"fmt"
	"regexp"
	"time"

	"github.com/imanjo/fiber-api/internal/contentquality"
	"github.com/imanjo/fiber-api/internal/database"
	"github.com/imanjo/fiber-api/internal/models"
	"github.com/imanjo/fiber-api/internal/repositories"
	"github.com/imanjo/fiber-api/internal/utils"
)

type PostService interface {
	List(countryID database.CountryID, filter *models.PostFilter, limit, offset int) ([]models.Post, int64, error)
	GetByID(countryID database.CountryID, id uint64) (*models.Post, error)
	IncrementView(countryID database.CountryID, id uint64) error
	Create(countryID database.CountryID, countryCode string, userID *uint, req *CreatePostRequest, imagePath string) (*models.Post, contentquality.ContentQualitySignal, error)
	Update(countryID database.CountryID, id uint64, req *UpdatePostRequest, callerID uint, callerIsAdmin bool) (*models.Post, contentquality.ContentQualitySignal, error)
	Delete(countryID database.CountryID, id uint64, callerID uint, callerIsAdmin bool) error
	GetSignedDownloadToken(countryID database.CountryID, fileID uint64) (string, error)
	GetFileBySignedToken(token string) (*models.File, string, error)
}

type CreatePostRequest struct {
	CategoryID      uint   `json:"category_id" form:"category_id" validate:"required_unless=Kind news"`
	Kind            string `json:"kind" form:"kind" validate:"omitempty,oneof=post news"`
	Title           string `json:"title" form:"title" validate:"required,min=3,max=500"`
	Content         string `json:"content" form:"content" validate:"required"`
	Alt             string `json:"alt" form:"alt" validate:"omitempty,max=255"`
	IsActive        bool   `json:"is_active" form:"is_active"`
	IsFeatured      bool   `json:"is_featured" form:"is_featured"`
	Keywords        string `json:"keywords" form:"keywords"`
	MetaDescription string `json:"meta_description" form:"meta_description" validate:"omitempty,max=500"`
}

type UpdatePostRequest struct {
	CategoryID      *uint   `json:"category_id" form:"category_id"`
	Title           string  `json:"title" form:"title"`
	Content         string  `json:"content" form:"content"`
	Alt             string  `json:"alt" form:"alt"`
	IsActive        *bool   `json:"is_active" form:"is_active"`
	IsFeatured      *bool   `json:"is_featured" form:"is_featured"`
	Keywords        string  `json:"keywords" form:"keywords"`
	MetaDescription string  `json:"meta_description" form:"meta_description"`
	ImagePath       *string `json:"image_path" form:"image_path"`
}

type postService struct {
	repo    repositories.PostRepository
	fileSvc *FileService
	cache   CacheService
	sitemap SitemapService
}

var unsafePostTextBlocks = regexp.MustCompile(`(?is)<\s*(script|style|object|embed|iframe|link|meta)\b[^>]*>.*?<\s*/\s*(script|style|object|embed|iframe|link|meta)\s*>|<\s*(script|style|object|embed|iframe|link|meta)\b[^>]*\/?>`)

func NewPostService(repo repositories.PostRepository, fileSvc *FileService, cache CacheService, sitemap ...SitemapService) PostService {
	service := &postService{repo: repo, fileSvc: fileSvc, cache: cache}
	if len(sitemap) > 0 {
		service.sitemap = sitemap[0]
	}
	return service
}

func (s *postService) scheduleSitemapRefresh(countryID database.CountryID) {
	if s.sitemap != nil {
		s.sitemap.ScheduleGenerate(database.CountryCode(countryID))
	}
}

func (s *postService) GetSignedDownloadToken(countryID database.CountryID, fileID uint64) (string, error) {
	if _, err := s.repo.GetFileByID(countryID, fileID); err != nil {
		return "", MapError(err)
	}
	jwtSvc := NewJWTService()
	return jwtSvc.GenerateDownloadToken(fileID, uint(countryID))
}

func (s *postService) GetFileBySignedToken(token string) (*models.File, string, error) {
	jwtSvc := NewJWTService()
	claims, err := jwtSvc.ValidateDownloadToken(token)
	if err != nil {
		return nil, "", MapError(err)
	}

	countryID := database.CountryID(claims.CountryID)
	file, err := s.repo.GetFileByID(countryID, claims.FileID)
	if err != nil {
		return nil, "", MapError(err)
	}

	var absPath string
	if s.fileSvc != nil {
		absPath, err = s.fileSvc.SafeGetAbsPath(file.FilePath)
		if err != nil {
			return nil, "", MapError(err)
		}
	} else {
		absPath = file.FilePath
	}

	go func() {
		_ = IncrementFileDownload(countryID, claims.FileID)
	}()

	return file, absPath, nil
}

func applyPendingPostViews(countryID database.CountryID, posts []models.Post) []models.Post {
	if len(posts) == 0 {
		return posts
	}
	ids := make([]uint64, 0, len(posts))
	for _, post := range posts {
		ids = append(ids, uint64(post.ID))
	}
	pending := ViewCounter.PendingViews(countryID, "posts", ids)
	if len(pending) == 0 {
		return posts
	}
	for i := range posts {
		if extra := pending[uint64(posts[i].ID)]; extra > 0 {
			posts[i].Views += int(extra)
		}
	}
	return posts
}

func (s *postService) List(countryID database.CountryID, filter *models.PostFilter, limit, offset int) ([]models.Post, int64, error) {
	cacheKey := utils.CacheKey("posts:list", countryID, limit, offset, filter)

	var cached struct {
		Posts []models.Post `json:"posts"`
		Total int64         `json:"total"`
	}

	if s.cache != nil && s.cache.Get(cacheKey, &cached) {
		return applyPendingPostViews(countryID, cached.Posts), cached.Total, nil
	}

	posts, total, err := s.repo.ListPaginated(countryID, filter, limit, offset)
	if err != nil {
		return nil, 0, MapError(err)
	}

	if s.cache != nil {
		_ = s.cache.Set(cacheKey, struct {
			Posts []models.Post `json:"posts"`
			Total int64         `json:"total"`
		}{
			Posts: posts,
			Total: total,
		}, 5*time.Minute)
	}

	return applyPendingPostViews(countryID, posts), total, nil
}

func (s *postService) GetByID(countryID database.CountryID, id uint64) (*models.Post, error) {
	post, err := s.repo.FindByID(countryID, id)
	return post, MapError(err)
}

func (s *postService) IncrementView(countryID database.CountryID, id uint64) error {
	return ViewCounter.IncrementPostView(countryID, id)
}

func (s *postService) uniqueSlug(countryID database.CountryID, base string, excludeID uint64) string {
	candidate := base
	for i := 1; ; i++ {
		if !s.repo.ExistsBySlug(countryID, candidate, excludeID) {
			return candidate
		}
		candidate = utils.NumberedSlug(base, i)
	}
}

func sanitizePostPlainText(value string) string {
	return utils.SanitizeInput(unsafePostTextBlocks.ReplaceAllString(value, ""))
}

func sanitizedOptionalText(value string) *string {
	sanitized := sanitizePostPlainText(value)
	if sanitized == "" {
		return nil
	}
	return &sanitized
}

func (s *postService) Create(countryID database.CountryID, countryCode string, userID *uint, req *CreatePostRequest, imagePath string) (*models.Post, contentquality.ContentQualitySignal, error) {
	title := sanitizePostPlainText(req.Title)
	slug := s.uniqueSlug(countryID, utils.GenerateSlug(title), 0)
	post := &models.Post{
		Title:      title,
		Content:    utils.StripBlockedLinks(utils.SanitizeHTML(req.Content)),
		Slug:       slug,
		IsActive:   req.IsActive,
		IsFeatured: req.IsFeatured,
		Country:    countryCode,
		Kind:       models.PostKindPost,
	}
	if req.Kind == models.PostKindNews {
		post.Kind = models.PostKindNews
	}

	// News has no sections.
	if req.CategoryID > 0 && post.Kind != models.PostKindNews {
		post.CategoryID = &req.CategoryID
	}
	if sanitized := sanitizedOptionalText(req.Alt); sanitized != nil {
		post.Alt = sanitized
	}
	if sanitized := sanitizedOptionalText(req.Keywords); sanitized != nil {
		post.Keywords = sanitized
	}
	if sanitized := sanitizedOptionalText(req.MetaDescription); sanitized != nil {
		post.MetaDescription = sanitized
	}
	if userID != nil {
		post.AuthorID = userID
	}
	post.Image = &imagePath

	if dupErr := s.enforceUniqueContent(countryID, 0, post.Title, post.Content); dupErr != nil {
		return nil, contentquality.ContentQualitySignal{}, dupErr
	}
	if thinErr := enforceMinimumDepthForPublish(post.IsActive, post.Content); thinErr != nil {
		return nil, contentquality.ContentQualitySignal{}, thinErr
	}

	if err := s.repo.Create(countryID, post); err != nil {
		return nil, contentquality.ContentQualitySignal{}, MapError(err)
	}

	if req.Keywords != "" {
		// Was passing the raw request value straight through — post.Keywords (the denormalized
		// text field, set above via sanitizedOptionalText) got sanitized, but the individual
		// Keyword rows this creates/links via repo.UpdateKeywords did not, so unescaped HTML
		// could land directly in the keywords table. Frontend rendering happens to auto-escape
		// today, but storage shouldn't depend on every future caller getting that right.
		if err := s.repo.UpdateKeywords(countryID, uint64(post.ID), sanitizePostPlainText(req.Keywords)); err != nil {
			fmt.Printf("failed to update keywords for post %d: %v\n", post.ID, err)
		}
	}

	if s.cache != nil {
		_ = s.cache.DeletePattern("posts:list:*")
	}
	s.scheduleSitemapRefresh(countryID)

	metaDescription := ""
	if post.MetaDescription != nil {
		metaDescription = *post.MetaDescription
	}
	signal := contentquality.BuildQualitySignal(metaDescription, post.Keywords != nil && *post.Keywords != "", countWords(stripHTML(post.Content)))
	return post, signal, nil
}

func (s *postService) Update(countryID database.CountryID, id uint64, req *UpdatePostRequest, callerID uint, callerIsAdmin bool) (*models.Post, contentquality.ContentQualitySignal, error) {
	post, err := s.repo.FindByID(countryID, id)
	if err != nil {
		return nil, contentquality.ContentQualitySignal{}, MapError(err)
	}

	if !callerIsAdmin && callerID > 0 && post.AuthorID != nil && *post.AuthorID != callerID {
		return nil, contentquality.ContentQualitySignal{}, ErrForbidden
	}

	if post.Kind == models.PostKindNews {
		// News has no sections; saving also clears one set by an older version.
		post.CategoryID = nil
		post.Category = nil
	} else if req.CategoryID != nil && *req.CategoryID > 0 {
		post.CategoryID = req.CategoryID
	}
	if req.Title != "" {
		title := sanitizePostPlainText(req.Title)
		post.Title = title
		post.Slug = s.uniqueSlug(countryID, utils.GenerateSlug(title), id)
	}
	if req.Content != "" {
		post.Content = utils.StripBlockedLinks(utils.SanitizeHTML(req.Content))
	}
	if req.IsActive != nil {
		post.IsActive = *req.IsActive
	}
	if req.IsFeatured != nil {
		post.IsFeatured = *req.IsFeatured
	}
	if sanitized := sanitizedOptionalText(req.Alt); sanitized != nil {
		post.Alt = sanitized
	}
	if sanitized := sanitizedOptionalText(req.Keywords); sanitized != nil {
		post.Keywords = sanitized
	}
	if sanitized := sanitizedOptionalText(req.MetaDescription); sanitized != nil {
		post.MetaDescription = sanitized
	}
	if req.ImagePath != nil {
		post.Image = sanitizedOptionalText(*req.ImagePath)
	}

	if dupErr := s.enforceUniqueContent(countryID, id, post.Title, post.Content); dupErr != nil {
		return nil, contentquality.ContentQualitySignal{}, dupErr
	}
	if thinErr := enforceMinimumDepthForPublish(post.IsActive, post.Content); thinErr != nil {
		return nil, contentquality.ContentQualitySignal{}, thinErr
	}

	if err := s.repo.Update(countryID, post); err != nil {
		return nil, contentquality.ContentQualitySignal{}, MapError(err)
	}

	if req.Keywords != "" {
		if err := s.repo.UpdateKeywords(countryID, id, sanitizePostPlainText(req.Keywords)); err != nil {
			fmt.Printf("failed to update keywords for post %d: %v\n", id, err)
		}
	}

	if s.cache != nil {
		_ = s.cache.DeletePattern("posts:list:*")
	}
	s.scheduleSitemapRefresh(countryID)

	metaDescription := ""
	if post.MetaDescription != nil {
		metaDescription = *post.MetaDescription
	}
	signal := contentquality.BuildQualitySignal(metaDescription, post.Keywords != nil && *post.Keywords != "", countWords(stripHTML(post.Content)))
	return post, signal, nil
}

// enforceUniqueContent blocks saving a post whose content is an exact- or near-duplicate of
// another post already in this country's database. See ArticleService.enforceUniqueContent
// for the matching article-side check and the reasoning (confirmed AdSense rejection driver).
// excludeID is 0 on create so nothing is excluded; on update it is the post's own id.
func (s *postService) enforceUniqueContent(countryID database.CountryID, excludeID uint64, title, content string) error {
	corpusRows, err := s.repo.ListContentForDuplicateCheck(countryID, excludeID)
	if err != nil {
		// Fail open: a hiccup in this secondary check must never block every post save.
		fmt.Printf("duplicate-content check failed to load corpus, allowing save: %v\n", err)
		return nil
	}
	corpus := make([]contentquality.SimilarityDocument, 0, len(corpusRows))
	for _, row := range corpusRows {
		corpus = append(corpus, contentquality.SimilarityDocument{
			Key: fmt.Sprintf("post:%d", row.ID), Title: row.Title, Content: row.Content,
		})
	}
	candidate := contentquality.SimilarityDocument{Key: fmt.Sprintf("post:%d", excludeID), Title: title, Content: content}
	matches := contentquality.DetectDuplicateAgainstCorpus(candidate, corpus, contentquality.DefaultSimilarityOptions())
	if len(matches) == 0 {
		return nil
	}
	best := matches[0]
	if best.Kind != contentquality.SimilarityKindExact && best.Kind != contentquality.SimilarityKindNear {
		return nil
	}
	return &DuplicateContentError{Kind: best.Kind, MatchKey: best.Key, MatchTitle: best.Title, Similarity: best.Similarity}
}

func (s *postService) Delete(countryID database.CountryID, id uint64, callerID uint, callerIsAdmin bool) error {
	post, err := s.repo.FindByID(countryID, id)
	if err != nil {
		return MapError(err)
	}

	if !callerIsAdmin && callerID > 0 && post.AuthorID != nil && *post.AuthorID != callerID {
		return ErrForbidden
	}

	err = s.repo.Delete(countryID, id)
	if err == nil {
		if s.cache != nil {
			_ = s.cache.DeletePattern("posts:list:*")
		}
		s.scheduleSitemapRefresh(countryID)
	}
	return MapError(err)
}
