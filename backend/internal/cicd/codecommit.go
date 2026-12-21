package cicd

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cgi"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindCCRepo   = "cc_repo"
	kindCCBranch = "cc_branch"
	kindCCCommit = "cc_commit"
)

type CCRepository struct {
	RepositoryId          string            `json:"repositoryId"`
	RepositoryName        string            `json:"repositoryName"`
	RepositoryDescription string            `json:"repositoryDescription,omitempty"`
	Arn                   string            `json:"Arn"`
	AccountId             string            `json:"accountId"`
	DefaultBranch         string            `json:"defaultBranch,omitempty"`
	CloneUrlHttp          string            `json:"cloneUrlHttp"`
	CloneUrlSsh           string            `json:"cloneUrlSsh"`
	CreationDate          float64           `json:"creationDate"`
	LastModifiedDate      float64           `json:"lastModifiedDate"`
	Tags                  map[string]string `json:"-"`
	Region                string            `json:"-"`
	BarePath              string            `json:"-"`
}

type CCBranch struct {
	RepoName   string `json:"repoName"`
	BranchName string `json:"branchName"`
	CommitId   string `json:"commitId"`
}

type CCCommit struct {
	CommitId       string            `json:"commitId"`
	TreeId         string            `json:"treeId"`
	Parents        []string          `json:"parents"`
	Message        string            `json:"message"`
	Author         map[string]string `json:"author"`
	Committer      map[string]string `json:"committer"`
	AdditionalData string            `json:"additionalData,omitempty"`
	RepoName       string            `json:"-"`
	Files          map[string]string `json:"_files,omitempty"` // path -> base64 content
}

// CodeCommitService provides a Go-authoritative AWS CodeCommit API and Smart HTTP server.
type CodeCommitService struct {
	store         *Store
	dataDir       string
	baseURL       string
	mu            sync.Mutex
	activeSession func() string
}

func NewCodeCommitService(store *Store, dataDir, baseURL string) *CodeCommitService {
	if baseURL == "" {
		baseURL = "http://127.0.0.1:4566"
	}
	return &CodeCommitService{
		store:   store,
		dataDir: filepath.Join(dataDir, "codecommit"),
		baseURL: strings.TrimRight(baseURL, "/"),
	}
}

func (s *CodeCommitService) SetActiveSessionFunc(fn func() string) {
	s.mu.Lock()
	s.activeSession = fn
	s.mu.Unlock()
}

func (s *CodeCommitService) repoDiskPath(sid, acct, reg, name string) string {
	safe := strings.ReplaceAll(name, "..", "")
	return filepath.Join(s.dataDir, sid, acct, reg, safe+".git")
}

func (s *CodeCommitService) initBareRepo(p string) {
	if _, err := exec.LookPath("git"); err != nil {
		_ = os.MkdirAll(p, 0o755)
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	cmd := exec.Command("git", "init", "--bare", p)
	_ = cmd.Run()
}

func computeCommitID(repo, parent, msg string, files map[string]string) string {
	h := sha1.New()
	h.Write([]byte(repo + "|" + parent + "|" + msg + "|"))
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		h.Write([]byte(k + ":" + files[k] + ";"))
	}
	h.Write([]byte(time.Now().UTC().Format(time.RFC3339Nano)))
	return hex.EncodeToString(h.Sum(nil))
}

func (s *CodeCommitService) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.store == nil {
		return false
	}
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	if reg == "" {
		reg = "us-east-1"
	}

	switch p.Operation {
	case "CreateRepository":
		var req struct {
			RepositoryName        string            `json:"repositoryName"`
			RepositoryDescription string            `json:"repositoryDescription"`
			Tags                  map[string]string `json:"tags"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || strings.TrimSpace(req.RepositoryName) == "" {
			writeJSON11Err(w, http.StatusBadRequest, "RepositoryNameRequiredException", "repositoryName is required")
			return true
		}
		var existing CCRepository
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCCRepo, req.RepositoryName, &existing); ok {
			writeJSON11Err(w, http.StatusBadRequest, "RepositoryNameExistsException", "Repository already exists: "+req.RepositoryName)
			return true
		}
		now := float64(time.Now().UTC().Unix())
		bare := s.repoDiskPath(sid, acct, reg, req.RepositoryName)
		s.initBareRepo(bare)
		repo := CCRepository{
			RepositoryId:          randID(16),
			RepositoryName:        req.RepositoryName,
			RepositoryDescription: req.RepositoryDescription,
			Arn:                   fmt.Sprintf("arn:aws:codecommit:%s:%s:%s", reg, acct, req.RepositoryName),
			AccountId:             acct,
			CloneUrlHttp:          fmt.Sprintf("%s/git/%s/%s/%s", s.baseURL, acct, reg, req.RepositoryName),
			CloneUrlSsh:           fmt.Sprintf("ssh://git-codecommit.%s.amazonaws.com/v1/repos/%s", reg, req.RepositoryName),
			CreationDate:          now,
			LastModifiedDate:      now,
			Tags:                  req.Tags,
			Region:                reg,
			BarePath:              bare,
		}
		if repo.Tags == nil {
			repo.Tags = map[string]string{}
		}
		if err := s.store.Put(ctx, sid, acct, reg, kindCCRepo, req.RepositoryName, repo); err != nil {
			writeJSON11Err(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return true
		}
		writeJSON11(w, http.StatusOK, map[string]any{"repositoryMetadata": repo})
		return true

	case "GetRepository":
		var req struct {
			RepositoryName string `json:"repositoryName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var repo CCRepository
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCCRepo, req.RepositoryName, &repo); !ok {
			writeJSON11Err(w, http.StatusBadRequest, "RepositoryDoesNotExistException", "Repository not found: "+req.RepositoryName)
			return true
		}
		writeJSON11(w, http.StatusOK, map[string]any{"repositoryMetadata": repo})
		return true

	case "BatchGetRepositories":
		var req struct {
			RepositoryNames []string `json:"repositoryNames"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		found := make([]CCRepository, 0, len(req.RepositoryNames))
		notFound := make([]string, 0)
		for _, name := range req.RepositoryNames {
			var repo CCRepository
			if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCCRepo, name, &repo); ok {
				found = append(found, repo)
			} else {
				notFound = append(notFound, name)
			}
		}
		writeJSON11(w, http.StatusOK, map[string]any{"repositories": found, "repositoriesNotFound": notFound})
		return true

	case "ListRepositories":
		repos, _ := ListTyped[CCRepository](ctx, s.store, sid, acct, reg, kindCCRepo)
		items := make([]map[string]string, 0, len(repos))
		for _, r := range repos {
			items = append(items, map[string]string{"repositoryId": r.RepositoryId, "repositoryName": r.RepositoryName})
		}
		writeJSON11(w, http.StatusOK, map[string]any{"repositories": items})
		return true

	case "DeleteRepository":
		var req struct {
			RepositoryName string `json:"repositoryName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var repo CCRepository
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCCRepo, req.RepositoryName, &repo); !ok {
			writeJSON11(w, http.StatusOK, map[string]any{})
			return true
		}
		_ = s.store.Delete(ctx, sid, acct, reg, kindCCRepo, req.RepositoryName)
		if repo.BarePath != "" {
			_ = os.RemoveAll(repo.BarePath)
		}
		writeJSON11(w, http.StatusOK, map[string]any{"repositoryId": repo.RepositoryId})
		return true

	case "CreateBranch":
		var req struct {
			RepositoryName string `json:"repositoryName"`
			BranchName     string `json:"branchName"`
			CommitId       string `json:"commitId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if _, ok := s.getRepo(ctx, sid, acct, reg, req.RepositoryName); !ok {
			writeJSON11Err(w, http.StatusBadRequest, "RepositoryDoesNotExistException", "Repository not found")
			return true
		}
		br := CCBranch{RepoName: req.RepositoryName, BranchName: req.BranchName, CommitId: req.CommitId}
		_ = s.store.Put(ctx, sid, acct, reg, kindCCBranch, req.RepositoryName+"|"+req.BranchName, br)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "GetBranch":
		var req struct {
			RepositoryName string `json:"repositoryName"`
			BranchName     string `json:"branchName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var br CCBranch
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCCBranch, req.RepositoryName+"|"+req.BranchName, &br); !ok {
			writeJSON11Err(w, http.StatusBadRequest, "BranchDoesNotExistException", "Branch not found: "+req.BranchName)
			return true
		}
		writeJSON11(w, http.StatusOK, map[string]any{"branch": map[string]string{"branchName": br.BranchName, "commitId": br.CommitId}})
		return true

	case "ListBranches":
		var req struct {
			RepositoryName string `json:"repositoryName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		all, _ := ListTyped[CCBranch](ctx, s.store, sid, acct, reg, kindCCBranch)
		names := make([]string, 0)
		for _, b := range all {
			if b.RepoName == req.RepositoryName {
				names = append(names, b.BranchName)
			}
		}
		writeJSON11(w, http.StatusOK, map[string]any{"branches": names})
		return true

	case "DeleteBranch":
		var req struct {
			RepositoryName string `json:"repositoryName"`
			BranchName     string `json:"branchName"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var br CCBranch
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCCBranch, req.RepositoryName+"|"+req.BranchName, &br); !ok {
			writeJSON11Err(w, http.StatusBadRequest, "BranchDoesNotExistException", "Branch not found")
			return true
		}
		_ = s.store.Delete(ctx, sid, acct, reg, kindCCBranch, req.RepositoryName+"|"+req.BranchName)
		writeJSON11(w, http.StatusOK, map[string]any{"deletedBranch": map[string]string{"branchName": br.BranchName, "commitId": br.CommitId}})
		return true

	case "PutFile":
		var req struct {
			RepositoryName string `json:"repositoryName"`
			BranchName     string `json:"branchName"`
			FileContent    string `json:"fileContent"` // base64
			FilePath       string `json:"filePath"`
			ParentCommitId string `json:"parentCommitId"`
			CommitMessage  string `json:"commitMessage"`
			Name           string `json:"name"`
			Email          string `json:"email"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || req.RepositoryName == "" || req.FilePath == "" {
			writeJSON11Err(w, http.StatusBadRequest, "InvalidArgumentException", "repositoryName and filePath required")
			return true
		}
		repo, ok := s.getRepo(ctx, sid, acct, reg, req.RepositoryName)
		if !ok {
			writeJSON11Err(w, http.StatusBadRequest, "RepositoryDoesNotExistException", "Repository not found")
			return true
		}
		if req.BranchName == "" {
			req.BranchName = "main"
		}
		files := map[string]string{}
		var parents []string
		if req.ParentCommitId != "" {
			var prev CCCommit
			if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCCCommit, req.RepositoryName+"|"+req.ParentCommitId, &prev); ok {
				for k, v := range prev.Files {
					files[k] = v
				}
				parents = []string{req.ParentCommitId}
			}
		} else {
			var br CCBranch
			if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCCBranch, req.RepositoryName+"|"+req.BranchName, &br); ok && br.CommitId != "" {
				var prev CCCommit
				if ok2, _ := s.store.Get(ctx, sid, acct, reg, kindCCCommit, req.RepositoryName+"|"+br.CommitId, &prev); ok2 {
					for k, v := range prev.Files {
						files[k] = v
					}
				}
				parents = []string{br.CommitId}
			}
		}
		fp := strings.TrimPrefix(req.FilePath, "/")
		files[fp] = req.FileContent
		cid := computeCommitID(req.RepositoryName, strings.Join(parents, ","), req.CommitMessage, files)
		now := time.Now().UTC().Format(time.RFC3339)
		cm := CCCommit{
			CommitId:  cid,
			TreeId:    cid[:16],
			Parents:   parents,
			Message:   req.CommitMessage,
			Author:    map[string]string{"name": req.Name, "email": req.Email, "date": now},
			Committer: map[string]string{"name": req.Name, "email": req.Email, "date": now},
			RepoName:  req.RepositoryName,
			Files:     files,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindCCCommit, req.RepositoryName+"|"+cid, cm)
		_ = s.store.Put(ctx, sid, acct, reg, kindCCBranch, req.RepositoryName+"|"+req.BranchName, CCBranch{RepoName: req.RepositoryName, BranchName: req.BranchName, CommitId: cid})
		if repo.DefaultBranch == "" {
			repo.DefaultBranch = req.BranchName
			repo.LastModifiedDate = float64(time.Now().UTC().Unix())
			_ = s.store.Put(ctx, sid, acct, reg, kindCCRepo, req.RepositoryName, repo)
		}
		s.syncCommitToBareGit(repo, req.BranchName, req.CommitMessage, req.Name, req.Email, files)
		writeJSON11(w, http.StatusOK, map[string]any{"commitId": cid, "blobId": cid[:12], "treeId": cm.TreeId})
		return true

	case "DeleteFile":
		var req struct {
			RepositoryName string `json:"repositoryName"`
			BranchName     string `json:"branchName"`
			FilePath       string `json:"filePath"`
			ParentCommitId string `json:"parentCommitId"`
			CommitMessage  string `json:"commitMessage"`
			Name           string `json:"name"`
			Email          string `json:"email"`
		}
		if err := json.Unmarshal(p.RawBody, &req); err != nil || req.RepositoryName == "" || req.FilePath == "" {
			writeJSON11Err(w, http.StatusBadRequest, "InvalidArgumentException", "repositoryName and filePath required")
			return true
		}
		repo, ok := s.getRepo(ctx, sid, acct, reg, req.RepositoryName)
		if !ok {
			writeJSON11Err(w, http.StatusBadRequest, "RepositoryDoesNotExistException", "Repository not found")
			return true
		}
		if req.BranchName == "" {
			req.BranchName = repo.DefaultBranch
			if req.BranchName == "" {
				req.BranchName = "main"
			}
		}
		prev, ok := s.resolveCommit(ctx, sid, acct, reg, req.RepositoryName, firstNonEmpty(req.ParentCommitId, req.BranchName))
		if !ok {
			writeJSON11Err(w, http.StatusBadRequest, "CommitDoesNotExistException", "Parent commit not found")
			return true
		}
		fp := strings.TrimPrefix(req.FilePath, "/")
		if _, exists := prev.Files[fp]; !exists {
			writeJSON11Err(w, http.StatusBadRequest, "FileDoesNotExistException", "File not found: "+fp)
			return true
		}
		files := make(map[string]string, len(prev.Files))
		for k, v := range prev.Files {
			if k != fp {
				files[k] = v
			}
		}
		parents := []string{prev.CommitId}
		msg := firstNonEmpty(req.CommitMessage, "Delete "+fp)
		cid := computeCommitID(req.RepositoryName, prev.CommitId, msg, files)
		now := time.Now().UTC().Format(time.RFC3339)
		cm := CCCommit{
			CommitId:  cid,
			TreeId:    cid[:16],
			Parents:   parents,
			Message:   msg,
			Author:    map[string]string{"name": req.Name, "email": req.Email, "date": now},
			Committer: map[string]string{"name": req.Name, "email": req.Email, "date": now},
			RepoName:  req.RepositoryName,
			Files:     files,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindCCCommit, req.RepositoryName+"|"+cid, cm)
		_ = s.store.Put(ctx, sid, acct, reg, kindCCBranch, req.RepositoryName+"|"+req.BranchName, CCBranch{RepoName: req.RepositoryName, BranchName: req.BranchName, CommitId: cid})
		repo.LastModifiedDate = float64(time.Now().UTC().Unix())
		_ = s.store.Put(ctx, sid, acct, reg, kindCCRepo, req.RepositoryName, repo)
		s.syncCommitToBareGit(repo, req.BranchName, msg, req.Name, req.Email, files)
		writeJSON11(w, http.StatusOK, map[string]any{"commitId": cid, "blobId": cid[:12], "treeId": cm.TreeId, "filePath": fp})
		return true

	case "CreateCommit":
		var req struct {
			RepositoryName string `json:"repositoryName"`
			BranchName     string `json:"branchName"`
			ParentCommitId string `json:"parentCommitId"`
			AuthorName     string `json:"authorName"`
			Email          string `json:"email"`
			CommitMessage  string `json:"commitMessage"`
			PutFiles       []struct {
				FilePath    string `json:"filePath"`
				FileContent string `json:"fileContent"`
			} `json:"putFiles"`
			DeleteFiles []struct {
				FilePath string `json:"filePath"`
			} `json:"deleteFiles"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		repo, ok := s.getRepo(ctx, sid, acct, reg, req.RepositoryName)
		if !ok {
			writeJSON11Err(w, http.StatusBadRequest, "RepositoryDoesNotExistException", "Repository not found")
			return true
		}
		if req.BranchName == "" {
			req.BranchName = "main"
		}
		files := map[string]string{}
		var parents []string
		if req.ParentCommitId != "" {
			var prev CCCommit
			if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCCCommit, req.RepositoryName+"|"+req.ParentCommitId, &prev); ok {
				for k, v := range prev.Files {
					files[k] = v
				}
				parents = []string{req.ParentCommitId}
			}
		}
		for _, pf := range req.PutFiles {
			files[strings.TrimPrefix(pf.FilePath, "/")] = pf.FileContent
		}
		for _, df := range req.DeleteFiles {
			delete(files, strings.TrimPrefix(df.FilePath, "/"))
		}
		cid := computeCommitID(req.RepositoryName, strings.Join(parents, ","), req.CommitMessage, files)
		now := time.Now().UTC().Format(time.RFC3339)
		cm := CCCommit{
			CommitId:  cid,
			TreeId:    cid[:16],
			Parents:   parents,
			Message:   req.CommitMessage,
			Author:    map[string]string{"name": req.AuthorName, "email": req.Email, "date": now},
			Committer: map[string]string{"name": req.AuthorName, "email": req.Email, "date": now},
			RepoName:  req.RepositoryName,
			Files:     files,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindCCCommit, req.RepositoryName+"|"+cid, cm)
		_ = s.store.Put(ctx, sid, acct, reg, kindCCBranch, req.RepositoryName+"|"+req.BranchName, CCBranch{RepoName: req.RepositoryName, BranchName: req.BranchName, CommitId: cid})
		if repo.DefaultBranch == "" {
			repo.DefaultBranch = req.BranchName
			_ = s.store.Put(ctx, sid, acct, reg, kindCCRepo, req.RepositoryName, repo)
		}
		s.syncCommitToBareGit(repo, req.BranchName, req.CommitMessage, req.AuthorName, req.Email, files)
		writeJSON11(w, http.StatusOK, map[string]any{"commitId": cid, "treeId": cm.TreeId})
		return true

	case "GetFile":
		var req struct {
			RepositoryName  string `json:"repositoryName"`
			CommitSpecifier string `json:"commitSpecifier"`
			FilePath        string `json:"filePath"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		cm, ok := s.resolveCommit(ctx, sid, acct, reg, req.RepositoryName, req.CommitSpecifier)
		if !ok {
			writeJSON11Err(w, http.StatusBadRequest, "CommitDoesNotExistException", "Commit not found")
			return true
		}
		fp := strings.TrimPrefix(req.FilePath, "/")
		b64, exists := cm.Files[fp]
		if !exists {
			writeJSON11Err(w, http.StatusBadRequest, "FileDoesNotExistException", "File not found: "+fp)
			return true
		}
		raw, _ := base64.StdEncoding.DecodeString(b64)
		writeJSON11(w, http.StatusOK, map[string]any{
			"commitId":    cm.CommitId,
			"blobId":      cm.CommitId[:12],
			"filePath":    fp,
			"fileMode":    "NORMAL",
			"fileSize":    len(raw),
			"fileContent": b64,
		})
		return true

	case "GetCommit":
		var req struct {
			RepositoryName string `json:"repositoryName"`
			CommitId       string `json:"commitId"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var cm CCCommit
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCCCommit, req.RepositoryName+"|"+req.CommitId, &cm); !ok {
			writeJSON11Err(w, http.StatusBadRequest, "CommitDoesNotExistException", "Commit not found")
			return true
		}
		// Strip internal _files from AWS JSON responses.
		writeJSON11(w, http.StatusOK, map[string]any{"commit": map[string]any{
			"commitId":  cm.CommitId,
			"treeId":    cm.TreeId,
			"parents":   cm.Parents,
			"message":   cm.Message,
			"author":    cm.Author,
			"committer": cm.Committer,
		}})
		return true

	case "GetFolder":
		var req struct {
			RepositoryName  string `json:"repositoryName"`
			CommitSpecifier string `json:"commitSpecifier"`
			FolderPath      string `json:"folderPath"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		cm, ok := s.resolveCommit(ctx, sid, acct, reg, req.RepositoryName, req.CommitSpecifier)
		if !ok {
			writeJSON11Err(w, http.StatusBadRequest, "CommitDoesNotExistException", "Commit not found")
			return true
		}
		prefix := strings.Trim(req.FolderPath, "/")
		if prefix != "" {
			prefix += "/"
		}
		seenDirs := map[string]bool{}
		subFolders := make([]map[string]string, 0)
		files := make([]map[string]string, 0)
		for fp := range cm.Files {
			clean := strings.TrimPrefix(fp, "/")
			if prefix != "" && !strings.HasPrefix(clean, prefix) {
				continue
			}
			rel := strings.TrimPrefix(clean, prefix)
			if rel == "" {
				continue
			}
			if slash := strings.IndexByte(rel, '/'); slash >= 0 {
				dir := rel[:slash]
				if !seenDirs[dir] {
					seenDirs[dir] = true
					subFolders = append(subFolders, map[string]string{
						"treeId":       cm.TreeId,
						"absolutePath": prefix + dir,
						"relativePath": dir,
					})
				}
			} else {
				files = append(files, map[string]string{
					"blobId":       cm.CommitId[:12],
					"absolutePath": clean,
					"relativePath": rel,
					"fileMode":     "NORMAL",
				})
			}
		}
		folderOut := strings.Trim(req.FolderPath, "/")
		if folderOut == "" {
			folderOut = "/"
		}
		writeJSON11(w, http.StatusOK, map[string]any{
			"commitId":      cm.CommitId,
			"folderPath":    folderOut,
			"treeId":        cm.TreeId,
			"subFolders":    subFolders,
			"files":         files,
			"symbolicLinks": []any{},
			"subModules":    []any{},
		})
		return true

	case "GetDifferences":
		var req struct {
			RepositoryName        string `json:"repositoryName"`
			BeforeCommitSpecifier string `json:"beforeCommitSpecifier"`
			AfterCommitSpecifier  string `json:"afterCommitSpecifier"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		after, ok := s.resolveCommit(ctx, sid, acct, reg, req.RepositoryName, req.AfterCommitSpecifier)
		if !ok {
			writeJSON11(w, http.StatusOK, map[string]any{"differences": []any{}})
			return true
		}
		beforeFiles := map[string]string{}
		if req.BeforeCommitSpecifier != "" {
			if before, ok := s.resolveCommit(ctx, sid, acct, reg, req.RepositoryName, req.BeforeCommitSpecifier); ok {
				beforeFiles = before.Files
			}
		}
		diffs := make([]map[string]any, 0)
		for k, v := range after.Files {
			old, existed := beforeFiles[k]
			if !existed {
				diffs = append(diffs, map[string]any{"changeType": "A", "afterBlob": map[string]string{"path": k, "mode": "100644"}})
			} else if old != v {
				diffs = append(diffs, map[string]any{"changeType": "M", "beforeBlob": map[string]string{"path": k, "mode": "100644"}, "afterBlob": map[string]string{"path": k, "mode": "100644"}})
			}
		}
		for k := range beforeFiles {
			if _, exists := after.Files[k]; !exists {
				diffs = append(diffs, map[string]any{"changeType": "D", "beforeBlob": map[string]string{"path": k, "mode": "100644"}})
			}
		}
		writeJSON11(w, http.StatusOK, map[string]any{"differences": diffs})
		return true

	case "TagResource", "UntagResource", "ListTagsForResource":
		return s.handleTags(w, ctx, sid, acct, reg, p)
	}
	return false
}

func (s *CodeCommitService) getRepo(ctx context.Context, sid, acct, reg, name string) (CCRepository, bool) {
	var repo CCRepository
	ok, _ := s.store.Get(ctx, sid, acct, reg, kindCCRepo, name, &repo)
	if ok && repo.BarePath == "" {
		repo.BarePath = s.repoDiskPath(sid, acct, reg, name)
	}
	return repo, ok
}

func (s *CodeCommitService) resolveCommit(ctx context.Context, sid, acct, reg, repoName, spec string) (CCCommit, bool) {
	if spec == "" {
		if repo, ok := s.getRepo(ctx, sid, acct, reg, repoName); ok && repo.DefaultBranch != "" {
			spec = repo.DefaultBranch
		} else {
			spec = "main"
		}
	}
	var cm CCCommit
	if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCCCommit, repoName+"|"+spec, &cm); ok {
		return cm, true
	}
	var br CCBranch
	if ok, _ := s.store.Get(ctx, sid, acct, reg, kindCCBranch, repoName+"|"+spec, &br); ok && br.CommitId != "" {
		if ok2, _ := s.store.Get(ctx, sid, acct, reg, kindCCCommit, repoName+"|"+br.CommitId, &cm); ok2 {
			return cm, true
		}
	}
	return CCCommit{}, false
}

func (s *CodeCommitService) handleTags(w http.ResponseWriter, ctx context.Context, sid, acct, reg string, p *gateway.ParsedRequest) bool {
	var req struct {
		ResourceArn string            `json:"resourceArn"`
		Tags        map[string]string `json:"tags"`
		TagKeys     []string          `json:"tagKeys"`
	}
	_ = json.Unmarshal(p.RawBody, &req)
	repos, _ := ListTyped[CCRepository](ctx, s.store, sid, acct, reg, kindCCRepo)
	var target *CCRepository
	for i := range repos {
		if repos[i].Arn == req.ResourceArn {
			target = &repos[i]
			break
		}
	}
	if target == nil {
		writeJSON11Err(w, http.StatusBadRequest, "ResourceArnRequiredException", "Repository ARN not found")
		return true
	}
	switch p.Operation {
	case "TagResource":
		if target.Tags == nil {
			target.Tags = map[string]string{}
		}
		for k, v := range req.Tags {
			target.Tags[k] = v
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindCCRepo, target.RepositoryName, *target)
		writeJSON11(w, http.StatusOK, map[string]any{})
	case "UntagResource":
		for _, k := range req.TagKeys {
			delete(target.Tags, k)
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindCCRepo, target.RepositoryName, *target)
		writeJSON11(w, http.StatusOK, map[string]any{})
	case "ListTagsForResource":
		writeJSON11(w, http.StatusOK, map[string]any{"tags": target.Tags})
	}
	return true
}

// GitHTTPHandler serves Git Smart HTTP for /git/{acct}/{reg}/{repo}/...
func (s *CodeCommitService) GitHTTPHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/git/")
		parts := strings.SplitN(rest, "/", 4)
		if len(parts) < 3 {
			http.NotFound(w, r)
			return
		}
		acct, reg, repo := parts[0], parts[1], strings.TrimSuffix(parts[2], ".git")
		if strings.Contains(acct, "..") || strings.Contains(reg, "..") || strings.Contains(repo, "..") {
			http.Error(w, "invalid path", http.StatusBadRequest)
			return
		}
		sid := "default"
		s.mu.Lock()
		if s.activeSession != nil {
			if active := s.activeSession(); active != "" {
				sid = active
			}
		}
		s.mu.Unlock()
		repoPath := s.repoDiskPath(sid, acct, reg, repo)
		if _, err := os.Stat(repoPath); err != nil {
			http.NotFound(w, r)
			return
		}
		// Prefer git http-backend when installed.
		if gitBin, err := exec.LookPath("git"); err == nil {
			sub := ""
			if len(parts) == 4 {
				sub = "/" + parts[3]
			}
			h := &cgi.Handler{
				Path: gitBin,
				Args: []string{"http-backend"},
				Env: []string{
					"GIT_PROJECT_ROOT=" + filepath.Dir(repoPath),
					"GIT_HTTP_EXPORT_ALL=1",
					"PATH_INFO=/" + filepath.Base(repoPath) + sub,
				},
			}
			h.ServeHTTP(w, r)
			if strings.Contains(r.URL.Path, "git-receive-pack") {
				s.syncBareGitToStore(r.Context(), sid, acct, reg, repo, repoPath)
			}
			return
		}
		// Pure-Go fallback for info/refs advertisement.
		if r.Method == http.MethodGet && len(parts) == 4 && parts[3] == "info/refs" {
			svc := r.URL.Query().Get("service")
			if svc == "" {
				svc = "git-upload-pack"
			}
			w.Header().Set("Content-Type", fmt.Sprintf("application/x-%s-advertisement", svc))
			pkt := fmt.Sprintf("# service=%s\n", svc)
			fmt.Fprintf(w, "%04x%s0000", len(pkt)+4, pkt)
			return
		}
		http.Error(w, "git binary unavailable", http.StatusNotImplemented)
	})
}

// SnapshotFiles returns the decoded file map of the latest commit on a branch for CodePipeline/CodeBuild.
func (s *CodeCommitService) SnapshotFiles(ctx context.Context, sid, acct, reg, repoName, branch string) (map[string][]byte, error) {
	cm, ok := s.resolveCommit(ctx, sid, acct, reg, repoName, branch)
	if !ok {
		return nil, fmt.Errorf("commit not found for %s@%s", repoName, branch)
	}
	out := make(map[string][]byte, len(cm.Files))
	for k, b64 := range cm.Files {
		raw, _ := base64.StdEncoding.DecodeString(b64)
		out[k] = raw
	}
	return out, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// syncCommitToBareGit writes the snapshot of files into the bare Git repository on disk so `git clone` sees API commits.
func (s *CodeCommitService) syncCommitToBareGit(repo CCRepository, branch, msg, authorName, authorEmail string, files map[string]string) {
	if repo.BarePath == "" {
		return
	}
	gitBin, err := exec.LookPath("git")
	if err != nil {
		return
	}
	if _, err := os.Stat(repo.BarePath); err != nil {
		s.initBareRepo(repo.BarePath)
	}
	if authorName == "" {
		authorName = "AWS Arena"
	}
	if authorEmail == "" {
		authorEmail = "arena@local"
	}
	if msg == "" {
		msg = "Update from CodeCommit API"
	}
	tmpIdx, err := os.CreateTemp("", "cc-idx-*")
	if err != nil {
		return
	}
	idxPath := tmpIdx.Name()
	_ = tmpIdx.Close()
	_ = os.Remove(idxPath)
	defer os.Remove(idxPath)

	baseEnv := append(os.Environ(),
		"GIT_DIR="+repo.BarePath,
		"GIT_INDEX_FILE="+idxPath,
		"GIT_AUTHOR_NAME="+authorName,
		"GIT_AUTHOR_EMAIL="+authorEmail,
		"GIT_COMMITTER_NAME="+authorName,
		"GIT_COMMITTER_EMAIL="+authorEmail,
	)

	paths := make([]string, 0, len(files))
	for k := range files {
		paths = append(paths, strings.TrimPrefix(k, "/"))
	}
	sort.Strings(paths)

	for _, fp := range paths {
		raw, err := base64.StdEncoding.DecodeString(files[fp])
		if err != nil {
			raw = []byte(files[fp])
		}
		ho := exec.Command(gitBin, "hash-object", "-w", "--stdin")
		ho.Env = baseEnv
		ho.Stdin = bytes.NewReader(raw)
		out, err := ho.Output()
		if err != nil {
			continue
		}
		sha := strings.TrimSpace(string(out))
		ui := exec.Command(gitBin, "update-index", "--add", "--cacheinfo", "100644,"+sha+","+fp)
		ui.Env = baseEnv
		_ = ui.Run()
	}

	wt := exec.Command(gitBin, "write-tree")
	wt.Env = baseEnv
	treeOut, err := wt.Output()
	if err != nil {
		return
	}
	treeSHA := strings.TrimSpace(string(treeOut))

	args := []string{"commit-tree", treeSHA, "-m", msg}
	rp := exec.Command(gitBin, "rev-parse", "--verify", "refs/heads/"+branch)
	rp.Env = baseEnv
	if parentOut, err := rp.Output(); err == nil {
		if parentSHA := strings.TrimSpace(string(parentOut)); parentSHA != "" {
			args = append(args, "-p", parentSHA)
		}
	}
	ct := exec.Command(gitBin, args...)
	ct.Env = baseEnv
	commitOut, err := ct.Output()
	if err != nil {
		return
	}
	commitSHA := strings.TrimSpace(string(commitOut))

	ur := exec.Command(gitBin, "update-ref", "refs/heads/"+branch, commitSHA)
	ur.Env = baseEnv
	_ = ur.Run()

	sr := exec.Command(gitBin, "symbolic-ref", "HEAD", "refs/heads/"+branch)
	sr.Env = baseEnv
	_ = sr.Run()
}

// syncBareGitToStore reads pushed branch heads & tree blobs from the bare Git repo back into SQLite.
func (s *CodeCommitService) syncBareGitToStore(ctx context.Context, sid, acct, reg, repoName, barePath string) {
	gitBin, err := exec.LookPath("git")
	if err != nil {
		return
	}
	baseEnv := append(os.Environ(), "GIT_DIR="+barePath)
	refsCmd := exec.Command(gitBin, "for-each-ref", "--format=%(refname:short) %(objectname)", "refs/heads")
	refsCmd.Env = baseEnv
	out, err := refsCmd.Output()
	if err != nil {
		return
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		brName, commitSHA := fields[0], fields[1]
		lsCmd := exec.Command(gitBin, "ls-tree", "-r", "--name-only", commitSHA)
		lsCmd.Env = baseEnv
		filesOut, err := lsCmd.Output()
		if err != nil {
			continue
		}
		files := map[string]string{}
		for _, fp := range strings.Split(strings.TrimSpace(string(filesOut)), "\n") {
			if fp == "" {
				continue
			}
			showCmd := exec.Command(gitBin, "show", commitSHA+":"+fp)
			showCmd.Env = baseEnv
			if raw, sErr := showCmd.Output(); sErr == nil {
				files[fp] = base64.StdEncoding.EncodeToString(raw)
			}
		}
		msgCmd := exec.Command(gitBin, "log", "-1", "--format=%s", commitSHA)
		msgCmd.Env = baseEnv
		msgOut, _ := msgCmd.Output()
		now := time.Now().UTC().Format(time.RFC3339)
		cm := CCCommit{
			CommitId:  commitSHA,
			TreeId:    commitSHA[:min(16, len(commitSHA))],
			Message:   strings.TrimSpace(string(msgOut)),
			Author:    map[string]string{"name": "git-push", "email": "", "date": now},
			Committer: map[string]string{"name": "git-push", "email": "", "date": now},
			RepoName:  repoName,
			Files:     files,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindCCCommit, repoName+"|"+commitSHA, cm)
		_ = s.store.Put(ctx, sid, acct, reg, kindCCBranch, repoName+"|"+brName, CCBranch{RepoName: repoName, BranchName: brName, CommitId: commitSHA})
	}
}
